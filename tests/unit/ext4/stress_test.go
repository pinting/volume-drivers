// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

// TestStress runs the core from many threads (host/stress.c) with ASan and with TSan; the
// volume must be fine for e2fsck afterwards.
func TestStress(t *testing.T) {
	asan := e4walk(t)
	tsan := filepath.Join(filepath.Dir(asan), "e4walk-tsan")
	if err := ext4img.BuildWalker(repoRoot(), tsan, "thread"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		mb   int64
		mkfs []string
	}{
		{"default", 64, nil},
		{"1k", 64, []string{"-b", "1024"}},
		{"full", 12, []string{"-b", "1024", "-J", "size=1"}},
		{"orphan-file", 64, []string{"-O", "orphan_file"}},
		{"orphan-list", 64, []string{"-O", "^orphan_file"}},
		{"bigalloc", 64, []string{"-O", "bigalloc", "-C", "16384"}},
		{"inline-ea", 64, []string{"-O", "inline_data,ea_inode"}},
		{"quota", 64, []string{"-O", "quota", "-b", "1024"}},
		{"casefold", 64, []string{"-O", "casefold", "-E", "encoding=utf8"}},
		{"no-journal", 64, []string{"-O", "^has_journal"}},
		{"ext3", 64, []string{"-t", "ext3"}},
		{"shutdown", 64, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			bins := []string{asan, tsan}
			if c.name == "shutdown" {
				bins = bins[:1]
			}
			for i, bin := range bins {
				img := filepath.Join(t.TempDir(), "img")
				if err := os.WriteFile(img, nil, 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Truncate(img, c.mb<<20); err != nil {
					t.Fatal(err)
				}
				run(t, "mkfs.ext4", append(append([]string{}, c.mkfs...), "-q", "-F", img)...)
				args := []string{"-w", img, "stress", "6", "4", "1"}
				if c.name == "shutdown" {
					args = append(args, "shutdown")
				}
				cmd := exec.Command(bin, args...)
				cmd.Env = append(os.Environ(), "TSAN_OPTIONS=history_size=4 suppressions="+
					filepath.Join(repoRoot(), "tests", "unit", "ext4", "host", "tsan.supp"))
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("run %d: %v\n%s", i, err, tail(string(out)))
				}
				if c.name == "shutdown" {
					// files were open, deleted: the next mount finishes them
					cmd := exec.Command(bin, "-w", img, "run", "/dev/null")
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("mounting again: %v\n%s", err, tail(string(out)))
					}
				}
				run(t, "e2fsck", "-fn", img)
			}
		})
	}
}
