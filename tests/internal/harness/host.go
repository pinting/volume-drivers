// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"bufio"
	"encoding/json"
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

// What the tests may take of the host: its memory, which it shares with others, and its SSDs, which every written
// byte wears out. The test disks and Windows' changes go to RAM; these checks notice if that isn't so any more.
const (
	maxWrittenPerDay = 40 << 30   // to the SSDs, by everybody
	minMemory        = 1500 << 20 // available
	minWork          = 6 << 30    // free for test disks; what failed tests left behind goes for it
	minRAM           = 1 << 30    // free for the VM's layers
	maxTop           = 3 << 30    // what Windows may have written to its disk before it gets a new one
)

// written is how much was written to the host's SSDs since it started, in bytes.
func written() (total int64) {
	stats, _ := filepath.Glob("/sys/block/*/stat")

	for _, p := range stats {
		if name := filepath.Base(filepath.Dir(p)); !strings.HasPrefix(name, "nvme") && !strings.HasPrefix(name, "sd") {
			continue
		}

		b, _ := os.ReadFile(p)

		if f := strings.Fields(string(b)); len(f) > 6 {
			n, _ := strconv.ParseInt(f[6], 10, 64)
			total += n * 512
		}
	}

	return total
}

// writtenToday is how much of it is today's: what ledger, a file, says was there when the day's first test began
// is subtracted.
func writtenToday(ledger string, now time.Time) int64 {
	var l struct {
		Day   string
		Start int64
	}

	b, _ := os.ReadFile(ledger)
	_ = json.Unmarshal(b, &l)
	total, day := written(), now.Format("2006-01-02")

	if l.Day != day || total < l.Start { // (less: the host has restarted)
		l.Day, l.Start = day, total
		b, _ := json.Marshal(l)
		_ = os.WriteFile(ledger, b, 0o644)
	}

	return total - l.Start
}

// memory returns the host's available memory, and how much of its swap space on disks is in use.
func memory() (available, swapped int64) {
	kib := func(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n << 10 }

	if f, err := os.Open("/proc/meminfo"); err == nil {
		defer f.Close()

		for s := bufio.NewScanner(f); s.Scan(); {
			if w := strings.Fields(s.Text()); len(w) > 1 && w[0] == "MemAvailable:" {
				available = kib(w[1])
			}
		}
	}

	b, _ := os.ReadFile("/proc/swaps")

	for _, line := range strings.Split(string(b), "\n") {
		if w := strings.Fields(line); len(w) > 3 && !strings.Contains(w[0], "zram") && w[0] != "Filename" {
			swapped += kib(w[3])
		}
	}

	return available, swapped
}

// checkPlace refuses directories for test disks that are on an SSD.
func checkPlace(path string) error {
	ok, what := image.InMemory(path)

	report.Logf("%s: %s", path, what)

	if !ok && os.Getenv("WLTEST_WEAR_DISK") == "" {
		return fmt.Errorf("%s isn't in RAM (%s): the tests write hundreds of gigabytes (set WLTEST_WEAR_DISK=1 to let them)", path, what)
	}

	return nil
}

// checkHost says why the host has no room for another test.
func (e *Env) checkHost() error {
	if n := writtenToday(filepath.Join(e.Root, "build", "written.json"), time.Now()); n > maxWrittenPerDay {
		return fmt.Errorf("%.1f GiB were written to the host's SSDs today", float64(n)/(1<<30))
	}

	available, swapped := memory()

	if swapped > e.swapped+(64<<20) {
		return fmt.Errorf("the host swaps to a disk (%d MiB)", swapped>>20)
	}

	if available < minMemory {
		return fmt.Errorf("the host has only %d MiB of memory left", available>>20)
	}

	if f := freeBytes(filepath.Dir(e.VM.Dir)); f >= 0 && f < minRAM {
		return fmt.Errorf("only %d MiB are left in %s", f>>20, filepath.Dir(e.VM.Dir))
	}

	return nil
}

func freeBytes(path string) int64 {
	var st syscall.Statfs_t

	if syscall.Statfs(path, &st) != nil {
		return -1
	}

	return int64(st.Bavail) * int64(st.Bsize)
}

// diskUsage returns the bytes allocated under path (sparse files count only what they hold).
func diskUsage(path string) int64 {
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
		if f := freeBytes(e.Work); f < 0 || f >= minFree {
			return
		}

		p := filepath.Join(e.Work, "t", d.Name())

		report.Logf("work: removing %s (kept from a failed test) to free space", p)

		_ = os.RemoveAll(p)
	}
}

// usage is the most that a test took of the host.
type usage struct{ work, top int64 }

// watchUsage samples what a test takes every few seconds until the returned function is called.
func (e *Env) watchUsage(dir string) (peak func() usage) {
	stop, result := make(chan struct{}), make(chan usage)

	go func() {
		var most usage
		sample := func() { most = usage{max(most.work, diskUsage(dir)), max(most.top, e.VM.Written())} }
		t := time.NewTicker(3 * time.Second)

		defer t.Stop()

		for {
			select {
			case <-stop:
				sample()
				result <- most

				return
			case <-t.C:
				sample()
			}
		}
	}()

	return func() usage {
		close(stop)

		return <-result
	}
}
