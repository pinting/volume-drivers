// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/fs"
)

var le = binary.LittleEndian

// Btrfs is Btrfs under WinBtrfs (a third party's driver, tested as it is shipped here):
// made by btrfs-progs' mkfs.btrfs as current distributions make it, checked by btrfs check
// (with the checksums of all data) and read back by btrfs restore. Volumes are made on the
// host, as they are on the Linux machine the disk comes from; chkdsk (WinBtrfs brings a
// library for it) isn't used.
type Btrfs struct {
	opts []string // extra mkfs.btrfs options
}

// New returns Btrfs that is made with extra mkfs.btrfs options.
func New(opts ...string) Btrfs {
	return Btrfs{opts: opts}
}

func init() {
	fs.Register(Btrfs{})
}

func (Btrfs) Name() string {
	return "btrfs"
}

func (Btrfs) Windows() string {
	return "Btrfs"
}

func (Btrfs) DriverName() string {
	return "btrfs.sys"
}

func (Btrfs) Caps() fs.Caps {
	return fs.Caps{
		Journaled:  true,
		ACLs:       true,
		Streams:    true,
		Sparse:     true,
		HostFiles:  true,
		HostOnly:   true,
		PartType:   0x83,
		OwnVolumes: true,
		Trim:       true,
		// (it writes everything to new places, and what it has freed stays taken for half a minute)
		MinSize: 1 << 30,
	}
}

func (Btrfs) ToleratesChkdsk(string) (bool, string) {
	return false, ""
}

// Mkfs makes the file system, with files (paths with / for subdirectories) by --rootdir.
func (b Btrfs) Mkfs(img string, size int64, label string, sector int, files image.Files) error {
	if err := image.CreateSparse(img, size); err != nil {
		return err
	}

	// -K: no TRIM, which would punch holes (see ext4.Mkfs)
	args := []string{"mkfs.btrfs", "-q", "-K", "-L", label}

	if size < 110<<20 {
		args = append(args, "-m", "single") // (the default, two copies, takes more)
	}

	args = append(args, b.opts...)

	if len(files) > 0 {
		src, err := files.WriteTemp(filepath.Dir(img))

		if err != nil {
			return err
		}

		defer os.RemoveAll(src)

		args = append(args, "--rootdir", src)
	}

	_, err := hostexec.Must(nil, append(args, img)...)

	return err
}

// MkfsArray makes one file system on several images; profile is that of the data and the metadata.
func MkfsArray(imgs []string, size int64, label, profile string) error {
	for _, img := range imgs {
		if err := image.CreateSparse(img, size); err != nil {
			return err
		}
	}

	_, err := hostexec.Must(nil, append([]string{"mkfs.btrfs", "-q", "-K", "-L", label, "-d", profile, "-m", profile}, imgs...)...)

	return err
}

// Check runs btrfs check, which also reads all data and checks it against its checksums.
func (Btrfs) Check(img string) (bool, string, error) {
	r, err := hostexec.Run(nil, 0, "btrfs", "check", "--readonly", "--check-data-csum", img)

	if err != nil {
		return false, "", err
	}

	return r.Code == 0, r.Output(), nil
}

// ReadFiles extracts every file with btrfs restore. Symlinks appear as "symlink:" + their target;
// the directories Windows manages itself are left out.
func (Btrfs) ReadFiles(img, work string) (image.Tree, error) {
	out, err := Restore(img, work)

	if err != nil {
		return nil, err
	}

	defer os.RemoveAll(out)

	return image.ReadTree(out, image.WindowsDirs...)
}

// VerifyLayout checks the superblock and its copies (at 64 MiB and 256 GiB): each must name
// its own place, and all the same file system, of the volume's size.
func (Btrfs) VerifyLayout(read func(off, n int64) ([]byte, error), size int64, sector int) error {
	var fsid []byte

	for _, off := range []int64{64 << 10, 64 << 20, 256 << 30} {
		if off+4096 > size {
			break
		}

		super, err := read(off, 4096)

		if err != nil {
			return err
		}

		if string(super[0x40:0x48]) != "_BHRfS_M" || int64(le.Uint64(super[0x30:])) != off {
			return fmt.Errorf("no Btrfs superblock at byte %d", off)
		}

		if total := int64(le.Uint64(super[0x70:])); total > size || total < size-size/16 {
			return fmt.Errorf("superblock at byte %d: %d bytes for a %d-byte volume", off, total, size)
		}

		if fsid == nil {
			fsid = super[0x20:0x30]
		}

		if !bytes.Equal(fsid, super[0x20:0x30]) {
			return fmt.Errorf("superblock at byte %d: another file system's", off)
		}
	}

	return nil
}
