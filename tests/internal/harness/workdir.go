// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
)

// DefaultWorkDir is the default scratch directory for hot-plugged test disk images,
// logs, and intermediate test outputs (on Linux /tmp is typically a tmpfs).
const DefaultWorkDir = "/tmp/volume-drivers"

// NewEnv initializes shared run state and creates the scratch directory.
// If work is empty, it defaults to DefaultWorkDir.
func NewEnv(root, work string, seed uint64) (*Env, error) {
	if work == "" {
		work = DefaultWorkDir
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return nil, err
	}
	// scratch left by an earlier run (per-test directories, shared caches); the VM overlay
	// in <work>/vm stays
	for _, d := range []string{"t", "shared"} {
		_ = os.RemoveAll(filepath.Join(work, d))
	}
	if err := os.MkdirAll(filepath.Join(work, "shared"), 0o755); err != nil {
		return nil, err
	}
	return &Env{
		Root:  root,
		Work:  work,
		VM:    vm.New(filepath.Join(root, "vm"), work),
		Seed:  seed,
		cache: map[string]any{},
	}, nil
}

// WorkBacking returns a human-readable description of whether path is backed by RAM
// (tmpfs/ramfs) or persistent disk storage.
func WorkBacking(path string) string {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return "unknown"
	}
	const (
		tmpfsMagic = 0x01021994
		ramfsMagic = 0x858458f6
	)
	totalGiB := float64(st.Blocks) * float64(st.Bsize) / (1 << 30)
	availGiB := float64(st.Bavail) * float64(st.Bsize) / (1 << 30)
	switch st.Type {
	case tmpfsMagic:
		return fmt.Sprintf("RAM (tmpfs, %.1f GiB free / %.1f GiB total)", availGiB, totalGiB)
	case ramfsMagic:
		return "RAM (ramfs)"
	default:
		return fmt.Sprintf("disk (%.1f GiB free)", availGiB)
	}
}

// DiskUsage returns the bytes allocated under path (sparse files count only what they hold).
func DiskUsage(path string) int64 {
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

func freeBytes(path string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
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

// watchPeak samples the disk usage of dir every few seconds until the returned function is
// called, which returns the largest value seen.
func watchPeak(dir string) (peak func() int64) {
	stop, result := make(chan struct{}), make(chan int64)
	go func() {
		most := DiskUsage(dir)
		t := time.NewTicker(3 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				result <- max(most, DiskUsage(dir))
				return
			case <-t.C:
				most = max(most, DiskUsage(dir))
			}
		}
	}()
	return func() int64 {
		close(stop)
		return <-result
	}
}
