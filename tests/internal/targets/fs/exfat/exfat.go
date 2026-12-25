// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package exfat

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf16"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/fs"
)

// ExFAT: made by exfatprogs' mkfs.exfat, checked by fsck.exfat, read by a small reader
// written here from the specification (independent of both Windows and exfatprogs).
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

func (ExFAT) Read(img, work string) (image.Tree, error) {
	r, err := openExfat(img)

	if err != nil {
		return nil, err
	}

	defer r.f.Close()

	t := image.Tree{}
	err = r.walk(nil, "", func(path string, e exfatEntry) error {
		// folders Windows manages itself (the shell makes a Recycle Bin on drives it mounts),
		// as the NTFS reader skips them
		if strings.HasPrefix(path, "System Volume Information") || strings.HasPrefix(path, "$RECYCLE.BIN") {
			return nil
		}

		data, err := r.chain(e)

		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}

		clear(data[e.valid:]) // (never written: Windows reads zeros there)

		t[path] = image.HashBytes(data)

		return nil
	})

	return t, err
}

func (ExFAT) VerifyLayout(read func(off, n int64) ([]byte, error), size int64, sector int) error {
	for _, s := range []int64{0, 12} { // main and backup boot regions
		b, err := read(s*int64(sector), int64(sector))

		if err != nil {
			return err
		}

		if string(b[3:11]) != "EXFAT   " {
			return fmt.Errorf("no exFAT boot sector at sector %d", s)
		}

		bps := int64(1) << b[108]

		if vl := int64(binary.LittleEndian.Uint64(b[72:])) * bps; vl > size || vl < size-size/16 {
			return fmt.Errorf("boot sector %d: volume length %d for a %d-byte volume", s, vl, size)
		}
	}

	return nil
}

func (ExFAT) ChkdskTolerates(string) (bool, string) {
	return false, ""
}

// exfatReader is a minimal read-only exFAT reader.
type exfatReader struct {
	f               *os.File
	fatOff, heapOff int64
	clusters, root  uint32
	bps, csize      int64
}

func openExfat(path string) (*exfatReader, error) {
	f, err := os.Open(path)

	if err != nil {
		return nil, err
	}

	bs := make([]byte, 512)

	if _, err := f.ReadAt(bs, 0); err != nil || string(bs[3:11]) != "EXFAT   " {
		f.Close()

		return nil, fmt.Errorf("%s: not exFAT", path)
	}

	le := binary.LittleEndian
	r := &exfatReader{f: f, bps: 1 << bs[108]}
	r.fatOff = int64(le.Uint32(bs[80:])) * r.bps
	r.heapOff = int64(le.Uint32(bs[88:])) * r.bps
	r.clusters = le.Uint32(bs[92:])
	r.root = le.Uint32(bs[96:])
	r.csize = r.bps << bs[109]

	return r, nil
}

func (r *exfatReader) fat(c uint32) (uint32, error) {
	b := make([]byte, 4)
	_, err := r.f.ReadAt(b, r.fatOff+int64(c)*4)

	return binary.LittleEndian.Uint32(b), err
}

func (r *exfatReader) cluster(c uint32) ([]byte, error) {
	if c < 2 || c >= r.clusters+2 {
		return nil, fmt.Errorf("bad cluster %d", c)
	}

	b := make([]byte, r.csize)
	_, err := r.f.ReadAt(b, r.heapOff+int64(c-2)*r.csize)

	return b, err
}

// chain reads what a file or directory has in its clusters.
func (r *exfatReader) chain(e exfatEntry) ([]byte, error) {
	if e.first == 0 || e.size == 0 {
		return []byte{}, nil
	}

	out := make([]byte, 0, e.size)
	c := e.first

	for n := (int64(e.size) + r.csize - 1) / r.csize; n > 0; n-- {
		b, err := r.cluster(c)

		if err != nil {
			return nil, err
		}

		out = append(out, b...)

		if e.contiguous {
			c++
		} else if c, err = r.fat(c); err != nil {
			return nil, err
		}
	}

	return out[:e.size], nil
}

// rootDir reads the root directory, which has no entry that tells its size: it goes on to the FAT's end mark.
func (r *exfatReader) rootDir() (data []byte, err error) {
	for c := r.root; c >= 2 && c < r.clusters+2; {
		b, err := r.cluster(c)

		if err != nil {
			return nil, err
		}

		data = append(data, b...)

		if c, err = r.fat(c); err != nil {
			return nil, err
		}
	}

	return data, nil
}

// exfatEntry is a file or directory, as its set of directory entries describes it.
type exfatEntry struct {
	name        string
	dir         bool
	first       uint32 // cluster
	valid, size uint64
	contiguous  bool // its clusters follow each other; the FAT has nothing of them
}

const (
	exfatFile   = 0x85 // the types of directory entries
	exfatStream = 0xC0
	exfatName   = 0xC1
)

// parseEntrySet reads the set of 32-byte entries that starts with the file entry at the start of data; n is its length.
func parseEntrySet(data []byte) (e exfatEntry, n int, err error) {
	le := binary.LittleEndian
	n = 32 * (int(data[1]) + 1)

	if n < 64 || n > len(data) {
		return e, 0, errors.New("truncated directory entry set")
	}

	e.dir = le.Uint16(data[4:])&0x10 != 0
	stream := data[32:64]

	if stream[0] != exfatStream {
		return e, 0, errors.New("missing stream extension")
	}

	e.contiguous = stream[1]&2 != 0
	e.valid, e.first, e.size = le.Uint64(stream[8:]), le.Uint32(stream[20:]), le.Uint64(stream[24:])
	var units []uint16

	for at := 64; at < n; at += 32 {
		if data[at] != exfatName {
			return e, 0, errors.New("missing file name entry")
		}

		for j := at + 2; j < at+32; j += 2 {
			units = append(units, le.Uint16(data[j:]))
		}
	}

	e.name = string(utf16.Decode(units[:min(int(stream[3]), len(units))]))

	if e.valid > e.size {
		err = fmt.Errorf("%s: %d valid bytes of %d", e.name, e.valid, e.size)
	}

	return e, n, err
}

// walk visits the files below a directory (nil: the root).
func (r *exfatReader) walk(dir *exfatEntry, prefix string, visit func(path string, e exfatEntry) error) (err error) {
	var data []byte

	if dir == nil {
		data, err = r.rootDir()
	} else {
		data, err = r.chain(*dir)
	}

	if err != nil {
		return err
	}

	for i := 0; i+32 <= len(data) && data[i] != 0; {
		if data[i] != exfatFile {
			i += 32

			continue
		}

		e, n, err := parseEntrySet(data[i:])

		if err != nil {
			return fmt.Errorf("directory /%s: %w", prefix, err)
		}

		if e.dir {
			err = r.walk(&e, prefix+e.name+"/", visit)
		} else {
			err = visit(prefix+e.name, e)
		}

		if err != nil {
			return err
		}

		i += n
	}

	return nil
}
