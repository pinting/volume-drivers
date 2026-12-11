// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	iofs "io/fs"
	"os"
	"path/filepath"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/targets/fs"
)

// Btrfs is Btrfs under WinBtrfs (a third party's driver, tested as it is shipped here):
// made by btrfs-progs' mkfs.btrfs as current distributions make it, checked by btrfs check
// (with the checksums of all data) and read back by btrfs restore. Volumes are made on the
// host, as they are on the Linux machine the disk comes from; chkdsk (WinBtrfs brings a
// library for it) isn't used.
type Btrfs struct {
	opts []string // extra mkfs.btrfs options
}

// With returns Btrfs that is made with extra mkfs.btrfs options.
func With(opts ...string) Btrfs { return Btrfs{opts} }

func init() { fs.Register(Btrfs{}) }

func (Btrfs) Name() string       { return "btrfs" }
func (Btrfs) Windows() string    { return "Btrfs" }
func (Btrfs) DriverName() string { return "btrfs.sys" }
func (Btrfs) Caps() fs.Caps {
	return fs.Caps{ACLs: true, Streams: true, Sparse: true, HostFiles: true, HostOnly: true,
		PartType: 0x83, OwnVolumes: true, Trim: true, KeepsDevices: true, LazyFlush: true,
		// (it writes everything to new places, and what it has freed stays taken for half a minute)
		MinSize: 1 << 30}
}

func (Btrfs) ChkdskTolerates(string) (bool, string) { return false, "" }

// Mkfs makes the file system, with files (paths with / for subdirectories) by --rootdir.
func (b Btrfs) Mkfs(img string, size int64, label string, sector int, files image.Files) error {
	if err := image.Sparse(img, size); err != nil {
		return err
	}
	// -K: no TRIM, which would punch holes (see ext4.Mkfs)
	args := []string{"-q", "-K", "-L", label}
	if size < 110<<20 {
		args = append(args, "-m", "single") // (the default, two copies, takes more)
	}
	args = append(args, b.opts...)
	if len(files) > 0 {
		src, err := os.MkdirTemp(filepath.Dir(img), "btrfssrc-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(src)
		for name, data := range files {
			p := filepath.Join(src, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(p, data, 0o644); err != nil {
				return err
			}
		}
		args = append(args, "--rootdir", src)
	}
	args = append(args, img)
	r, err := hostexec.Run(nil, 0, append([]string{"mkfs.btrfs"}, args...)...)
	if err != nil {
		return err
	}
	if r.Code != 0 {
		return fmt.Errorf("mkfs.btrfs %s: %s", strings.Join(args, " "), report.Tail(r.Output(), 1500))
	}
	return nil
}

// Check runs btrfs check, which also reads all data and checks it against its checksums.
func (Btrfs) Check(img string) (bool, string, error) {
	r, err := hostexec.Run(nil, 0, "btrfs", "check", "--readonly", "--check-data-csum", img)
	if err != nil {
		return false, "", err
	}
	return r.Code == 0, r.Output(), nil
}

// Read extracts every file with btrfs restore. Symlinks appear as "symlink:" + their target;
// the directories Windows manages itself are left out.
func (Btrfs) Read(img, work string) (image.Tree, error) {
	out, err := os.MkdirTemp(work, "btrfsx-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(out)
	r, err := hostexec.Run(nil, 0, "btrfs", "restore", "-S", "-s", img, out) // (-s: snapshots too)
	if err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("btrfs restore of %s: %s", img, report.Tail(r.Output(), 1500))
	}
	t := image.Tree{}
	err = filepath.WalkDir(out, func(p string, d iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(out, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() && (strings.EqualFold(rel, "System Volume Information") || strings.EqualFold(rel, "$RECYCLE.BIN")) {
			return filepath.SkipDir
		}
		switch {
		case d.Type()&iofs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			t[rel] = "symlink:" + target
		case d.Type().IsRegular():
			h, err := image.FileSHA256(p)
			if err != nil {
				return err
			}
			t[rel] = h
		}
		return nil
	})
	return t, err
}

// VerifyLayout checks the superblock and its copies (at 64 MiB and 256 GiB): each must name
// its own place, and all the same file system, of the volume's size.
func (Btrfs) VerifyLayout(read func(off, n int64) ([]byte, error), size int64, sector int) error {
	var fsid []byte
	for _, off := range []int64{64 << 10, 64 << 20, 256 << 30} {
		if off+4096 > size {
			break
		}
		sb, err := read(off, 4096)
		if err != nil {
			return err
		}
		le := binary.LittleEndian
		if string(sb[0x40:0x48]) != "_BHRfS_M" || int64(le.Uint64(sb[0x30:])) != off {
			return fmt.Errorf("no Btrfs superblock at byte %d", off)
		}
		if total := int64(le.Uint64(sb[0x70:])); total > size || total < size-size/16 {
			return fmt.Errorf("superblock at byte %d: %d bytes for a %d-byte volume", off, total, size)
		}
		if fsid == nil {
			fsid = sb[0x20:0x30]
		} else if !bytes.Equal(fsid, sb[0x20:0x30]) {
			return fmt.Errorf("superblock at byte %d: another file system's", off)
		}
	}
	return nil
}
