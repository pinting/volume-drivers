// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/targets/fs"
)

// Ext4 is ext4 under WinExt4: made by e2fsprogs' mkfs.ext4 (with files, from a directory:
// mkfs.ext4 -d), checked by e2fsck -fn and read back by debugfs rdump, all independent of
// the driver. Windows can't format ext4 or chkdsk it: volumes are always made on the host.
//
// Variants share the code and differ in mkfs options (the feature matrix): "ext4" is
// mkfs.ext4's default, as current distributions make it.
type Ext4 struct {
	name string
	opts []string // extra mkfs.ext4 options
}

func init() {
	fs.Register(Ext4{name: "ext4"})
}

// New returns ext4 that is made with extra mkfs.ext4 options.
func New(opts ...string) Ext4 {
	return Ext4{name: "ext4", opts: opts}
}

func (e Ext4) Name() string {
	return e.name
}

func (Ext4) Windows() string {
	return "ext4"
}

func (Ext4) DriverName() string {
	return "winext4.sys"
}

func (Ext4) Caps() fs.Caps {
	return fs.Caps{
		Journaled:  true,
		Streams:    true,
		ACLs:       true,
		Sparse:     true,
		HostFiles:  true,
		HostOnly:   true,
		PartType:   0x83,
		OwnVolumes: true,
		Trim:       true,
	}
}

// Mkfs makes the file system; files (paths with / for subdirectories) are put in by
// mkfs.ext4 -d. The block size is at least the sector size.
func (e Ext4) Mkfs(img string, size int64, label string, sector int, files image.Files) error {
	if err := image.CreateSparse(img, size); err != nil {
		return err
	}

	// nodiscard: mke2fs punches holes in an image file and then counts on them reading
	// zeros (it leaves the inode tables and the journal unwritten and marks the tables
	// zeroed), which isn't so once the image is encrypted sparsely (see luks.Container), nor
	// on a real dm-crypt device
	args := []string{"mkfs.ext4", "-F", "-q", "-L", label, "-E", "root_owner=0:0,nodiscard"}

	if sector > 1024 {
		args = append(args, "-b", strconv.Itoa(max(sector, 4096)))
	}

	args = append(args, e.opts...)

	if len(files) > 0 {
		src, err := files.WriteTemp(filepath.Dir(img))

		if err != nil {
			return err
		}

		defer os.RemoveAll(src)

		args = append(args, "-d", src)
	}

	_, err := hostexec.Must(nil, append(args, img)...)

	return err
}

// Check runs e2fsck -fn (forced, read-only): exit code 0 is a clean file system.
func (Ext4) Check(img string) (bool, string, error) {
	r, err := hostexec.Run(nil, 0, "e2fsck", "-fn", img)

	if err != nil {
		return false, "", err
	}

	return r.Code == 0, r.Output(), nil
}

// ReadFiles extracts every file with debugfs rdump. Symlinks appear as "symlink:" + their
// target instead of a hash; lost+found (made by mkfs) is left out.
func (Ext4) ReadFiles(img, work string) (image.Tree, error) {
	out, err := os.MkdirTemp(work, "ext4x-")

	if err != nil {
		return nil, err
	}

	defer os.RemoveAll(out)

	r, err := hostexec.Run(nil, 0, "debugfs", "-R", "rdump / "+out, img)

	if err != nil {
		return nil, err
	}

	problems := findRdumpProblems(r.Output())

	if r.Code != 0 || len(problems) > 0 {
		return nil, fmt.Errorf("debugfs rdump of %s: %s", img, report.Tail(strings.Join(problems, "\n"), 1500))
	}

	return image.ReadTree(out, "lost+found")
}

// findRdumpProblems returns what debugfs complains about, but for the owners, which it needs root to restore.
func findRdumpProblems(out string) []string {
	var problems []string

	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "rdump:") && !strings.Contains(line, "while changing ownership") {
			problems = append(problems, line)
		}
	}

	return problems
}

const superMagic = 0xEF53

// VerifyLayout checks the primary superblock (it must describe the whole volume) and the
// backup in group 1.
func (Ext4) VerifyLayout(read func(off, n int64) ([]byte, error), size int64, sector int) error {
	super, err := read(1024, 1024)

	if err != nil {
		return err
	}

	le := binary.LittleEndian

	if le.Uint16(super[56:]) != superMagic {
		return errors.New("no ext4 superblock at byte 1024")
	}

	blockSize := int64(1024) << le.Uint32(super[24:])
	blocks := int64(le.Uint32(super[4:]))
	perGroup := int64(le.Uint32(super[32:]))
	backup := int64(le.Uint32(super[20:])) + perGroup // s_first_data_block: 1 with 1 KiB blocks

	if le.Uint32(super[96:])&0x80 != 0 { // INCOMPAT_64BIT
		blocks |= int64(le.Uint32(super[0x150:])) << 32
	}

	if blocks*blockSize > size || blocks*blockSize < size-perGroup*blockSize {
		return fmt.Errorf("superblock: %d blocks of %d bytes for a %d-byte volume", blocks, blockSize, size)
	}

	if blocks <= backup {
		return nil // one group only
	}

	copied, err := read(backup*blockSize, 1024)

	if err != nil {
		return err
	}

	if le.Uint16(copied[56:]) != superMagic || le.Uint16(copied[90:]) != 1 { // s_block_group_nr
		return fmt.Errorf("no backup superblock of group 1 at byte %d", backup*blockSize)
	}

	return nil
}

func (Ext4) ToleratesChkdsk(string) (bool, string) {
	return false, ""
}
