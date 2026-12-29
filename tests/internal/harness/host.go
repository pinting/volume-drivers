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

// How much of the host's memory the tests can use, as they share it with others. Test disks and
// changes by Windows go here rather than to the SSDs, so as not to wear these out.
const (
	minMemory = 1500 << 20 // available memory
	minWork   = 6 << 30    // free space for test disks, for which we delete those of failed tests if necessary
	leastWork = 3 << 30    // don't start a test with less than this, in case others have filled up the filesystem
	minRAM    = 1 << 30    // free space for the layers of the VM
	maxTop    = 3 << 30    // start a new Windows once it has written this much to its disk
)

// busyShare is how much of the host's CPU time can be in use before QEMU's USB disks start losing
// requests.
const busyShare = 0.6

// IsHostBusy measures the host's CPU usage for one second. If other programs take up all of the
// CPUs, QEMU's USB disks occasionally lose a request, and Windows only repeats it after 22 seconds
// (event 153 from "disk"). This doesn't happen for NVMe disks, or if QEMU has
// tests/thirdparty/qemu-usb-storage.patch.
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

// readProcessorTimes returns the idle time and the total time of the CPUs in ticks.
func readProcessorTimes() (int64, int64) {
	var idle, total int64

	data, _ := os.ReadFile("/proc/stat")
	line, _, _ := strings.Cut(string(data), "\n")

	for i, field := range strings.Fields(line) {
		n, _ := strconv.ParseInt(field, 10, 64)

		if i == 4 || i == 5 { // idle and iowait
			idle += n
		}

		if i > 0 && i < 9 { // the rest is already included in these
			total += n
		}
	}

	return idle, total
}

// readMemory returns the host's available memory and how much it has swapped out to disks.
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

// readSwapped leaves out zram, as this is in memory.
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

// checkPlace returns an error if the directory for test disks is on an SSD.
func checkPlace(path string) error {
	ok, what := image.IsInMemory(path)

	report.Logf("%s: %s", path, what)

	if !ok && os.Getenv("WLTEST_WEAR_DISK") == "" {
		return fmt.Errorf("%s isn't in RAM (%s): the tests write hundreds of gigabytes (set WLTEST_WEAR_DISK=1 to let them)", path, what)
	}

	return nil
}

// checkHost returns an error if the host doesn't have enough room for another test.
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

// measureUsage returns the number of bytes allocated below path. For sparse files this doesn't
// include holes.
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

// pruneFailedWork deletes the directories of failed tests, starting with the oldest, until the
// filesystem has at least minFree bytes free.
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

// usage is the most that a test has used on the host.
type usage struct {
	work int64 // for test disks
	top  int64 // for Windows' own disk
}

// watchUsage measures the usage of a test every few seconds, until the function that it returns is
// called.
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
