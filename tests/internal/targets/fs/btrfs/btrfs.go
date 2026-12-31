// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/fs"
)

var le = binary.LittleEndian

// Btrfs is Btrfs using WinBtrfs, which is a third-party driver that we test in the version
// distributed here. Volumes are created on the host using mkfs.btrfs, with the defaults of current
// distributions, as if the disk had come from a Linux machine. They're checked using btrfs check,
// including the checksums of all data, and read using btrfs restore. We don't use chkdsk, although
// WinBtrfs has a library for it.
type Btrfs struct {
	opts  []string          // additional options for mkfs.btrfs
	links map[string]string // symlinks to add when there are files, with their targets
}

// New returns Btrfs with additional options for mkfs.btrfs.
func New(opts ...string) Btrfs {
	return Btrfs{opts: opts}
}

// WithLinks returns b, but new filesystems with files also get these symlinks, given with their targets.
func (b Btrfs) WithLinks(links map[string]string) Btrfs {
	b.links = links

	return b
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
		// everything gets written to a new place, and freed space only becomes available after half a
		// minute
		MinSize: 1 << 30,
	}
}

func (Btrfs) ToleratesChkdsk(string) (bool, string) {
	return false, ""
}

// Mkfs creates the filesystem. files are added using --rootdir, with slashes in their names for
// subdirectories.
func (b Btrfs) Mkfs(img string, size int64, label string, sector int, files image.Files) error {
	if err := image.CreateSparse(img, size); err != nil {
		return err
	}

	// -K disables TRIM, which would create holes (see ext4.Mkfs)
	args := []string{"mkfs.btrfs", "-q", "-K", "-L", label}

	if size < 110<<20 {
		args = append(args, "-m", "single") // the default is two copies, which takes up more space
	}

	args = append(args, b.opts...)

	if len(files) > 0 {
		src, err := files.WriteTemp(filepath.Dir(img))

		if err != nil {
			return err
		}

		defer os.RemoveAll(src)

		for name, target := range b.links {
			if err := os.Symlink(target, filepath.Join(src, name)); err != nil {
				return err
			}
		}

		args = append(args, "--rootdir", src)
	}

	_, err := hostexec.Must(nil, append(args, img)...)

	return err
}

// MkfsArray creates a filesystem on several images with these sizes. profile is used for both data and metadata, or they are
// separate ones: raid1+raid0 for example is raid1 metadata and raid0 data.
func MkfsArray(imgs []string, sizes []int64, label, profile string) error {
	for i, img := range imgs {
		if err := image.CreateSparse(img, sizes[i]); err != nil {
			return err
		}
	}

	metadata, data, separate := strings.Cut(profile, "+")

	if !separate {
		data = metadata
	}

	_, err := hostexec.Must(nil, append([]string{"mkfs.btrfs", "-q", "-K", "-L", label, "-d", data, "-m", metadata}, imgs...)...)

	return err
}

// Check runs btrfs check, which also reads all data and verifies its checksums.
func (Btrfs) Check(img string) (bool, string, error) {
	r, err := hostexec.Run(nil, 0, "btrfs", "check", "--readonly", "--check-data-csum", img)

	if err != nil {
		return false, "", err
	}

	return r.Code == 0, r.Output(), nil
}

// ReadFiles extracts all files using btrfs restore. For symlinks the result is "symlink:" and the
// target. The directories created by Windows are left out.
func (Btrfs) ReadFiles(img, work string) (image.Tree, error) {
	out, err := Restore(img, work)

	if err != nil {
		return nil, err
	}

	defer os.RemoveAll(out)

	return image.ReadTree(out, image.WindowsDirs...)
}

// VerifyLayout checks the superblock and its copies at 64 MiB and 256 GiB. Each has to contain its
// own location, and all have to be for the same filesystem with the size of the volume.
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
