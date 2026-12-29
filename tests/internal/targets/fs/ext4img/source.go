// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package ext4img creates the ext4 test images. It contains a source tree with cases that ext4 has
// to handle correctly (sizes around block boundaries, holes, deep extent trees, files over 4 GiB,
// symlinks, hard links, FIFOs, Unicode and long names, xattrs), a set of mkfs.ext4 profiles, and a
// parser for the manifests written by e4walk (the driver's core compiled for the host) and by
// e4diag walk in the guest. It's used for both the unit tests on the host and the tests in the VM.
package ext4img

import (
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// ComputeCRC returns the checksum of a file's contents as used in the manifest (CRC32C).
func ComputeCRC(b []byte) string {
	return fmt.Sprintf("%08x", crc32.Checksum(b, castagnoli))
}

// ComputeFileCRC does the same as ComputeCRC for a file, without reading all of it into memory. The
// sparse ones are several GiB in size.
func ComputeFileCRC(path string) (string, error) {
	file, err := os.Open(path)

	if err != nil {
		return "", err
	}

	defer file.Close()

	hash := crc32.New(castagnoli)

	if _, err := io.CopyBuffer(hash, struct{ io.Reader }{file}, make([]byte, 1<<20)); err != nil {
		return "", err
	}

	return fmt.Sprintf("%08x", hash.Sum32()), nil
}

// GeneratePattern returns n bytes that only depend on the seed.
func GeneratePattern(seed, n int) []byte {
	r := rand.New(rand.NewSource(int64(seed)))
	b := make([]byte, n)

	r.Read(b)

	return b
}

// Opts selects the optional parts of the source tree.
type Opts struct {
	LongNames  int  // number of files with 200-byte names in "long/", for a deeper htree
	BigXattr   bool // include an xattr of 8000 bytes (needs ea_inode)
	NoXattr    bool
	Casefold   bool // include a directory "cf" for casefolding
	SmallFiles int  // number of files in "big/"
}

// CreateSourceRoot creates a temporary directory for source trees. On ext4 the large xattrs only
// fit if ea_inode is enabled, which it usually isn't, and we'd get "no space left on device". This
// isn't a problem on tmpfs.
func CreateSourceRoot() (string, error) {
	var failed error

	for _, parent := range []string{os.TempDir(), "/ram", "/dev/shm"} {
		dir, err := os.MkdirTemp(parent, "ext4-sources-")

		if err != nil {
			failed = err

			continue
		}

		failed = syscall.Setxattr(dir, "user.try", make([]byte, 8000), 0)

		if failed == nil {
			return dir, syscall.Removexattr(dir, "user.try")
		}

		_ = os.Remove(dir)
	}

	return "", fmt.Errorf("no file system for files with large xattrs: %w", failed)
}

// source is a tree that's being created. After the first error nothing else gets created.
type source struct {
	root string
	err  error
}

func (s *source) path(p string) string {
	return filepath.Join(s.root, p)
}

func (s *source) try(do func() error) {
	if s.err == nil {
		s.err = do()
	}
}

func (s *source) mkdir(p string) {
	s.try(func() error { return os.MkdirAll(s.path(p), 0o755) })
}

func (s *source) write(p string, data []byte) {
	s.mkdir(filepath.Dir(p))
	s.try(func() error { return os.WriteFile(s.path(p), data, 0o644) })
}

func (s *source) chmod(p string, mode os.FileMode) {
	s.try(func() error { return os.Chmod(s.path(p), mode) })
}

func (s *source) symlink(target, p string) {
	s.try(func() error { return os.Symlink(target, s.path(p)) })
}

func (s *source) xattr(p, name string, value []byte) {
	s.try(func() error { return syscall.Setxattr(s.path(p), name, value, 0) })
}

// piece is a range of data in a file.
type piece struct {
	at   int64
	data []byte
}

// sparse creates a file with holes between these ranges.
func (s *source) sparse(p string, pieces ...piece) {
	s.try(func() error {
		f, err := os.Create(s.path(p))

		if err != nil {
			return err
		}

		for _, x := range pieces {
			_, failed := f.WriteAt(x.data, x.at)
			err = errors.Join(err, failed)
		}

		return errors.Join(err, f.Close())
	})
}

// CreateSource creates the tree that gets copied by mkfs.ext4 -d.
func CreateSource(root string, o Opts) error {
	s := &source{root: root}

	s.sizes()
	s.holes()
	s.links()
	s.names(o)

	if !o.NoXattr {
		s.xattrs(o.BigXattr)
	}

	return s.err
}

func (s *source) sizes() {
	s.write("a.txt", []byte("hello\n"))
	s.write("empty", nil)
	s.write("tiny", []byte("x"))
	s.write("fifty", GeneratePattern(1, 50))   // fits into the inode (60 bytes)
	s.write("seventy", GeneratePattern(2, 70)) // doesn't fit

	for i, n := range []int{511, 512, 513, 1023, 1024, 1025, 4095, 4096, 4097, 65535, 65536, 65537} {
		s.write(fmt.Sprintf("sizes/s%d", n), GeneratePattern(10+i, n))
	}

	s.write("dir/sub/deep/file.bin", GeneratePattern(3, 300000))
	s.write("big5m", GeneratePattern(4, 5<<20))
	s.mkdir("emptydir")
}

func (s *source) holes() {
	s.sparse("sparse", piece{at: 0, data: []byte("start")}, piece{at: 3 << 20, data: []byte("middle")}, piece{at: 10 << 20, data: []byte("end")})

	// Every other 4 KiB block contains data, so that there are lots of extents and the extent tree is
	// deeper.
	var every []piece

	for i := range 1200 {
		every = append(every, piece{at: int64(i) * 8192, data: GeneratePattern(100+i, 4096)})
	}

	s.sparse("frag", every...)
	// over 4 GiB but mostly a hole (triple indirect if blocks are 1 KiB)
	s.sparse("huge", piece{at: 0, data: []byte("head")}, piece{at: 5 << 30, data: []byte("tail")})
}

func (s *source) links() {
	s.symlink("a.txt", "short")
	s.symlink(strings.Repeat("x", 100)+"/long/target/path", "longlink")
	s.symlink(strings.Repeat("y", 1000), "verylonglink")
	s.try(func() error { return os.Link(s.path("dir/sub/deep/file.bin"), s.path("hard")) })
	s.try(func() error { return syscall.Mkfifo(s.path("fifo"), 0o640) })
}

func (s *source) names(o Opts) {
	s.write("ünïcødé ✓ 日本語 🎉", []byte("u"))
	s.write(strings.Repeat("n", 255), []byte("255"))
	s.write("UPPER", []byte("upper"))
	s.write("upper", []byte("lower"))
	s.write("with space.and.dots...", []byte("d"))
	s.write("perm/ro", []byte("ro"))
	s.chmod("perm/ro", 0o444)
	s.write("perm/exec", []byte("#!/bin/sh\n"))
	s.chmod("perm/exec", 0o755)

	for i := range o.SmallFiles {
		s.write(fmt.Sprintf("big/file_%d", i), []byte(strconv.Itoa(i)))
	}

	for i := range o.LongNames {
		s.write(fmt.Sprintf("long/%0200d", i), nil)
	}

	if o.Casefold {
		s.write("cf/Hello.txt", []byte("hi"))
		s.write("cf/STRASSE", []byte("s"))
		s.write("cf/ÉCOLE", []byte("e"))

		for i := range 400 {
			s.write(fmt.Sprintf("cf/Mixed_Case_%d", i), nil)
		}
	}
}

func (s *source) xattrs(big bool) {
	s.write("xattrs", []byte("x"))
	s.xattr("xattrs", "user.small", []byte("v"))
	s.xattr("xattrs", "user.medium", GeneratePattern(5, 200))
	s.xattr("xattrs", "user.empty", nil)

	if big {
		s.xattr("xattrs", "user.big", GeneratePattern(6, 8000))
	}

	s.mkdir("xdir")
	s.xattr("xdir", "user.d", []byte("dir"))
}
