// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/qmp"
)

// kernelStart is the lowest address that we record. User programs are of no interest.
const kernelStart = 0xffff000000000000

var (
	ripRE = regexp.MustCompile(`RIP=([0-9a-f]+)`)
	rspRE = regexp.MustCompile(`RSP=([0-9a-f]+)`)
)

// startProfile samples what the VM's CPUs are doing in the kernel, and writes this to a file until
// the returned function is called. It does nothing if path is empty. The file starts with the
// addresses of the drivers ("BASE address name"), followed by a line for each sample ("S time cpu
// address stack..."). PROF_CPUS is the number of CPUs (3).
func startProfile(c *harness.Ctx, path string) func() {
	if path == "" {
		return func() {}
	}

	f, err := os.Create(path)

	c.Must(err, "creating the profile")
	fmt.Fprintln(f, c.RunPS("& '"+c.Tool("costs.exe")+"' bases", time.Minute).Stdout)

	done := make(chan struct{})
	cpus := harness.GetEnvInt("PROF_CPUS", 3)

	var group sync.WaitGroup

	group.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
			}

			for cpu := range cpus {
				sampleCPU(c, f, cpu)
			}
		}
	})

	return func() {
		close(done)
		group.Wait()
		f.Close()
	}
}

// sampleCPU writes the instruction pointer of a CPU and what's on its stack, unless it's idle or in a
// user program.
func sampleCPU(c *harness.Ctx, w io.Writer, cpu int) {
	registers, err := runMonitor(c, "info registers", cpu)

	if err != nil || strings.Contains(registers, "HLT=1") {
		return
	}

	rip, rsp := ripRE.FindStringSubmatch(registers), rspRE.FindStringSubmatch(registers)

	if rip == nil || rsp == nil {
		return
	}

	if at, err := strconv.ParseUint(rip[1], 16, 64); err != nil || at < kernelStart {
		return
	}

	stack, _ := runMonitor(c, "x /160gx 0x"+rsp[1], cpu)

	fmt.Fprintf(w, "S %d %d %s", time.Now().UnixMilli(), cpu, rip[1])

	for line := range strings.Lines(stack) {
		if _, values, ok := strings.Cut(line, ": "); ok {
			fmt.Fprintf(w, " %s", strings.TrimSpace(values))
		}
	}

	fmt.Fprintln(w)
}

func runMonitor(c *harness.Ctx, command string, cpu int) (string, error) {
	var out string

	err := c.VM.QMP("human-monitor-command", qmp.Args{"command-line": command, "cpu-index": cpu}, &out)

	return out, err
}
