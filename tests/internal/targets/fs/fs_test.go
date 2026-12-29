// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs_test

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/targets/fs"

	_ "volume-drivers.test/internal/targets/fs/btrfs"
	_ "volume-drivers.test/internal/targets/fs/exfat"
	_ "volume-drivers.test/internal/targets/fs/ext4"
	_ "volume-drivers.test/internal/targets/fs/ntfs"
)

var hostTools = []string{
	"mkntfs", "mkfs.exfat", "ntfsfix", "fsck.exfat", "7z", "mkfs.ext4", "e2fsck", "debugfs", "mkfs.btrfs", "btrfs",
}

// TestHostRoundTrip checks the functions for the host for all filesystems. An image that we create
// has to pass the check, contain the files that were added, and have its structures where
// VerifyLayout expects them.
func TestHostRoundTrip(t *testing.T) {
	for _, tool := range hostTools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("missing " + tool)
		}
	}

	for _, f := range fs.List() {
		for _, sector := range []int{512, 4096} {
			t.Run(fmt.Sprintf("%s/%d", f.Name(), sector), func(t *testing.T) { checkRoundTrip(t, f, sector) })
		}
	}
}

func checkRoundTrip(t *testing.T, f fs.FileSystem, sector int) {
	const size = 64 << 20

	dir := t.TempDir()
	img := filepath.Join(dir, "fs.img")
	files := chooseFiles(f)

	if err := f.Mkfs(img, size, "WLTEST", sector, files); err != nil {
		t.Fatal(err)
	}

	ok, out, err := f.Check(img)

	if err != nil || !ok {
		t.Fatalf("check: %v %v\n%s", ok, err, out)
	}

	got, err := f.ReadFiles(img, dir)

	if err != nil {
		t.Fatal(err)
	}

	if problems := image.CompareTrees(files.Hash(), got); len(problems) > 0 {
		t.Errorf("read back: %v", problems)
	}

	read := func(off, n int64) ([]byte, error) { return image.ReadAt(img, off, n) }

	if err := f.VerifyLayout(read, size, sector); err != nil {
		t.Errorf("layout: %v", err)
	}
}

func chooseFiles(f fs.FileSystem) image.Files {
	if !f.Caps().HostFiles {
		return nil
	}

	files := image.Files{
		"a.bin": pattern.Bytes(1, 2, 70000),
		"empty": nil,
	}

	if f.Name() != "ntfs" { // ntfscp can't create directories
		files["dir/sub/b.bin"] = pattern.Bytes(3, 4, 5000)
	}

	return files
}
