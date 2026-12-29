// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package exfat

import (
	"fmt"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/fs"
)

// ExFAT is exFAT, created using mkfs.exfat from exfatprogs and checked using fsck.exfat. For
// reading files we have a small reader based on the specification, so that it's independent of both
// Windows and exfatprogs.
type ExFAT struct{}

func init() {
	fs.Register(ExFAT{})
}

func (ExFAT) Name() string {
	return "exfat"
}

func (ExFAT) Windows() string {
	return "exFAT"
}

func (ExFAT) DriverName() string {
	return ""
}

func (ExFAT) Caps() fs.Caps {
	return fs.Caps{}
}

func (ExFAT) Mkfs(img string, size int64, label string, sector int, files image.Files) error {
	if len(files) > 0 {
		return fs.ErrNoHostFiles
	}

	if err := image.CreateSparse(img, size); err != nil {
		return err
	}

	_, err := hostexec.Must(nil, "mkfs.exfat", "-s", strconv.Itoa(sector), "-L", label, img)

	return err
}

func (ExFAT) Check(img string) (bool, string, error) {
	r, err := hostexec.Run(nil, 0, "fsck.exfat", "-n", "-v", img)

	if err != nil {
		return false, "", err
	}

	return r.Code == 0, r.Output(), nil
}

func (ExFAT) ReadFiles(img, work string) (image.Tree, error) {
	r, err := openReader(img)

	if err != nil {
		return nil, err
	}

	defer r.file.Close()

	tree := image.Tree{}
	err = r.walkRoot(func(path string, e entry) error {
		// Skip the directories created by Windows, as for NTFS. The shell creates a Recycle Bin on drives
		// that it mounts.
		if strings.HasPrefix(path, "System Volume Information") || strings.HasPrefix(path, "$RECYCLE.BIN") {
			return nil
		}

		data, err := r.readChain(e)

		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}

		clear(data[e.valid:]) // this part hasn't been written, and Windows returns zeroes for it

		tree[path] = image.HashBytes(data)

		return nil
	})

	return tree, err
}

func (ExFAT) VerifyLayout(read func(off, n int64) ([]byte, error), size int64, sector int) error {
	for _, at := range []int64{0, 12} { // main and backup boot regions
		boot, err := read(at*int64(sector), int64(sector))

		if err != nil {
			return err
		}

		if string(boot[3:11]) != signature {
			return fmt.Errorf("no exFAT boot sector at sector %d", at)
		}

		length := int64(le.Uint64(boot[72:])) << boot[108]

		if length > size || length < size-size/16 {
			return fmt.Errorf("boot sector %d: volume length %d for a %d-byte volume", at, length, size)
		}
	}

	return nil
}

func (ExFAT) ToleratesChkdsk(string) (bool, string) {
	return false, ""
}
