// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
)

// What the tests may take of the host's memory, which it shares with others. The test disks and Windows' changes go
// there and not to the SSDs, which every written byte wears out.
const (
	minMemory = 1500 << 20 // available
	minWork   = 6 << 30    // free for test disks; what failed tests left behind goes for it
	leastWork = 3 << 30    // without it, no test begins: others may have filled the place
	minRAM    = 1 << 30    // free for the VM's layers
	maxTop    = 3 << 30    // what Windows may have written to its disk before it gets a new one
)

// countWritten returns how many bytes were written to the host's SSDs since it started.
func countWritten() int64 {
	var total int64

	stats, _ := filepath.Glob("/sys/block/*/stat")

	for _, path := range stats {
		name := filepath.Base(filepath.Dir(path))

		if !strings.HasPrefix(name, "nvme") && !strings.HasPrefix(name, "sd") {
			continue
		}

		data, _ := os.ReadFile(path)

		if fields := strings.Fields(string(data)); len(fields) > 6 {
			sectors, _ := strconv.ParseInt(fields[6], 10, 64)
			total += sectors * 512
		}
	}

	return total
}

// busyShare is how much of the host's processors may be in use before QEMU's USB disks lose requests.
const busyShare = 0.6

// IsHostBusy watches the host's processors for a second. When other programs take them all, QEMU's USB disks lose a
// request now and then, and Windows repeats it only after 22 seconds (event 153 of "disk"). NVMe disks don't.
func (c *Ctx) IsHostBusy() bool {
	idle, total := readProcessorTimes()

	time.Sleep(time.Second)

	idleAfter, totalAfter := readProcessorTimes()
	share := 1 - float64(idleAfter-idle)/float64(max(totalAfter-total, 1))

	if share > busyShare {
		c.Logf("the host is busy: %.0f %% of its processors", share*100)
	}

	return share > busyShare
}

// readProcessorTimes returns how long the processors were idle, and all of their time, in ticks.
func readProcessorTimes() (int64, int64) {
	var idle, total int64

	data, _ := os.ReadFile("/proc/stat")
	line, _, _ := strings.Cut(string(data), "\n")

	for i, field := range strings.Fields(line) {
		n, _ := strconv.ParseInt(field, 10, 64)

		if i == 4 || i == 5 { // idle, and waiting for a disk
			idle += n
		}

		if i > 0 && i < 9 { // (what follows is in the others already)
			total += n
		}
	}

	return idle, total
}

// readMemory returns the host's available memory and how much of its swap space on disks is in use.
func readMemory() (int64, int64) {
	return readAvailable(), readSwapped()
}

func readAvailable() int64 {
	data, _ := os.ReadFile("/proc/meminfo")

	for _, line := range strings.Split(string(data), "\n") {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == "MemAvailable:" {
			return parseKiB(fields[1])
		}
	}

	return 0
}

// readSwapped leaves out zram, which is memory.
func readSwapped() int64 {
	var swapped int64

	data, _ := os.ReadFile("/proc/swaps")

	for _, line := range strings.Split(string(data), "\n") {
		if fields := strings.Fields(line); len(fields) > 3 && !strings.Contains(fields[0], "zram") && fields[0] != "Filename" {
			swapped += parseKiB(fields[3])
		}
	}

	return swapped
}

func parseKiB(text string) int64 {
	n, _ := strconv.ParseInt(text, 10, 64)

	return n << 10
}

// checkPlace refuses directories for test disks that are on an SSD.
func checkPlace(path string) error {
	ok, what := image.IsInMemory(path)

	report.Logf("%s: %s", path, what)

	if !ok && os.Getenv("WLTEST_WEAR_DISK") == "" {
		return fmt.Errorf("%s isn't in RAM (%s): the tests write hundreds of gigabytes (set WLTEST_WEAR_DISK=1 to let them)", path, what)
	}

	return nil
}

// checkHost says why the host has no room for another test.
func (e *Env) checkHost() error {
	available, swapped := readMemory()

	if swapped > e.swapped+(64<<20) {
		return fmt.Errorf("the host swaps to a disk (%d MiB)", swapped>>20)
	}

	if available < minMemory {
		return fmt.Errorf("the host has only %d MiB of memory left", available>>20)
	}

	if f := getFreeBytes(e.Work); f >= 0 && f < leastWork {
		return fmt.Errorf("only %d MiB are left in %s", f>>20, e.Work)
	}

	if f := getFreeBytes(filepath.Dir(e.VM.Dir)); f >= 0 && f < minRAM {
		return fmt.Errorf("only %d MiB are left in %s", f>>20, filepath.Dir(e.VM.Dir))
	}

	return nil
}

func getFreeBytes(path string) int64 {
	var st syscall.Statfs_t

	if syscall.Statfs(path, &st) != nil {
		return -1
	}

	return int64(st.Bavail) * int64(st.Bsize)
}

// measureUsage returns the bytes allocated under path (sparse files count only what they hold).
func measureUsage(path string) int64 {
	var total int64
	_ = filepath.Walk(path, func(_ string, fi os.FileInfo, err error) error {
		if err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				total += st.Blocks * 512
			}
		}

		return nil
	})

	return total
}

// pruneFailedWork removes the scratch directories kept from failed tests, oldest first,
// while the work file system has less than minFree bytes free.
func (e *Env) pruneFailedWork(minFree int64) {
	dirs, _ := os.ReadDir(filepath.Join(e.Work, "t"))

	sort.Slice(dirs, func(i, j int) bool {
		a, _ := dirs[i].Info()
		b, _ := dirs[j].Info()

		return a != nil && b != nil && a.ModTime().Before(b.ModTime())
	})

	for _, d := range dirs {
		if f := getFreeBytes(e.Work); f < 0 || f >= minFree {
			return
		}

		p := filepath.Join(e.Work, "t", d.Name())

		report.Logf("work: removing %s (kept from a failed test) to free space", p)

		_ = os.RemoveAll(p)
	}
}

// usage is the most that a test took of the host.
type usage struct {
	work int64 // on the test disks
	top  int64 // of Windows' own disk
}

// watchUsage samples what a test takes every few seconds until the returned function is called.
func (e *Env) watchUsage(dir string) func() usage {
	stop, result := make(chan struct{}), make(chan usage)

	go func() {
		var peak usage

		ticker := time.NewTicker(3 * time.Second)

		defer ticker.Stop()

		for running := true; running; {
			select {
			case <-stop:
				running = false
			case <-ticker.C:
			}

			peak.work = max(peak.work, measureUsage(dir))
			peak.top = max(peak.top, e.VM.Written())
		}

		result <- peak
	}()

	return func() usage {
		close(stop)

		return <-result
	}
}
