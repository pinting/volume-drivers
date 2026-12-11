// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs_test

import (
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

// The host side of every file system: an image it makes checks clean, reads back with the
// files put in, and has its structures where VerifyLayout looks.
func TestHostRoundTrip(t *testing.T) {
	for _, name := range fs.Names() {
		f, _ := fs.Lookup(name)
		for _, sector := range []int{512, 4096} {
			t.Run(name+"/"+map[int]string{512: "512", 4096: "4096"}[sector], func(t *testing.T) {
				for _, tool := range []string{"mkntfs", "mkfs.exfat", "ntfsfix", "fsck.exfat", "7z", "mkfs.ext4", "e2fsck", "debugfs", "mkfs.btrfs", "btrfs"} {
					if _, err := exec.LookPath(tool); err != nil {
						t.Skip("missing " + tool)
					}
				}
				dir := t.TempDir()
				img := filepath.Join(dir, "fs.img")
				var files image.Files
				if f.Caps().HostFiles {
					files = image.Files{"a.bin": pattern.Bytes(1, 2, 70000), "empty": nil}
					if name == "ext4" || name == "btrfs" {
						files["dir/sub/b.bin"] = pattern.Bytes(3, 4, 5000)
					}
				}
				const size = 64 << 20
				if err := f.Mkfs(img, size, "WLTEST", sector, files); err != nil {
					t.Fatal(err)
				}
				ok, out, err := f.Check(img)
				if err != nil || !ok {
					t.Fatalf("check: %v %v\n%s", ok, err, out)
				}
				got, err := f.Read(img, dir)
				if err != nil {
					t.Fatal(err)
				}
				if p := image.Compare(files.Tree(), got, "System Volume Information"); len(p) > 0 {
					t.Errorf("read back: %v", p)
				}
				read := func(off, n int64) ([]byte, error) { return image.ReadAt(img, off, n) }
				if err := f.VerifyLayout(read, size, sector); err != nil {
					t.Errorf("layout: %v", err)
				}
			})
		}
	}
}
