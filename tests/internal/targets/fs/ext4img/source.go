// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package ext4img makes the ext4 test images: a source tree with the cases ext4 must get
// right (sizes around block boundaries, holes, deep extent trees, files over 4 GiB,
// symlinks, hard links, FIFOs, unicode and long names, xattrs), a matrix of mkfs.ext4
// profiles over it, and the manifest format of e4walk (the core built for the host),
// which the guest's e4diag walk writes too. The host unit tests and the VM tests share it.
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

var castag = crc32.MakeTable(crc32.Castagnoli)

// CrcOf is the manifest's content checksum (crc32c).
func CrcOf(b []byte) string {
	return fmt.Sprintf("%08x", crc32.Checksum(b, castag))
}

// CrcOfFile is CrcOf of a file's contents, without holding them in memory: the sparse ones are of several GiB.
func CrcOfFile(p string) (string, error) {
	f, err := os.Open(p)

	if err != nil {
		return "", err
	}

	defer f.Close()

	h := crc32.New(castag)

	if _, err := io.CopyBuffer(h, struct{ io.Reader }{f}, make([]byte, 1<<20)); err != nil {
		return "", err
	}

	return fmt.Sprintf("%08x", h.Sum32()), nil
}

// Pattern is n bytes of deterministic data.
func Pattern(seed, n int) []byte {
	r := rand.New(rand.NewSource(int64(seed)))
	b := make([]byte, n)

	r.Read(b)

	return b
}

// Opts selects optional parts of the source tree.
type Opts struct {
	LongNames  int  // files with 200-byte names in "long/" (htree depth)
	BigXattr   bool // an 8000-byte xattr (needs ea_inode)
	NoXattr    bool
	Casefold   bool // a "cf" directory for casefolding
	SmallFiles int  // files in "big/"
}

// SourceRoot makes a temporary directory for source trees. Their large xattrs fit into an ext4 only with ea_inode, which
// is seldom on: without it they fail with "no space left on device". A tmpfs takes them.
func SourceRoot() (dir string, err error) {
	for _, parent := range []string{os.TempDir(), "/ram", "/dev/shm"} {
		if dir, err = os.MkdirTemp(parent, "ext4-sources-"); err != nil {
			continue
		}

		if err = syscall.Setxattr(dir, "user.try", make([]byte, 8000), 0); err == nil {
			return dir, syscall.Removexattr(dir, "user.try")
		}

		_ = os.Remove(dir)
	}

	return "", fmt.Errorf("no file system for files with large xattrs: %w", err)
}

// source is a tree in the making. After the first failure nothing more is made.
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

// piece is some of a file's data.
type piece struct {
	at   int64
	data []byte
}

// sparse makes a file with holes between the pieces.
func (s *source) sparse(p string, pieces ...piece) {
	s.try(func() error {
		f, err := os.Create(s.path(p))

		if err != nil {
			return err
		}

		for _, x := range pieces {
			_, werr := f.WriteAt(x.data, x.at)
			err = errors.Join(err, werr)
		}

		return errors.Join(err, f.Close())
	})
}

// MakeSource writes the tree mkfs.ext4 -d copies.
func MakeSource(root string, o Opts) error {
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
	s.write("fifty", Pattern(1, 50))   // fits inline (60 bytes)
	s.write("seventy", Pattern(2, 70)) // doesn't

	for i, n := range []int{511, 512, 513, 1023, 1024, 1025, 4095, 4096, 4097, 65535, 65536, 65537} {
		s.write(fmt.Sprintf("sizes/s%d", n), Pattern(10+i, n))
	}

	s.write("dir/sub/deep/file.bin", Pattern(3, 300000))
	s.write("big5m", Pattern(4, 5<<20))
	s.mkdir("emptydir")
}

func (s *source) holes() {
	s.sparse("sparse", piece{0, []byte("start")}, piece{3 << 20, []byte("middle")}, piece{10 << 20, []byte("end")})

	// fragmented: data in every other 4 KiB block (many extents: a deeper extent tree)
	var every []piece

	for i := range 1200 {
		every = append(every, piece{int64(i) * 8192, Pattern(100+i, 4096)})
	}

	s.sparse("frag", every...)
	// over 4 GiB, mostly a hole (triple indirect blocks with 1 KiB blocks)
	s.sparse("huge", piece{0, []byte("head")}, piece{5 << 30, []byte("tail")})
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
	s.xattr("xattrs", "user.medium", Pattern(5, 200))
	s.xattr("xattrs", "user.empty", nil)

	if big {
		s.xattr("xattrs", "user.big", Pattern(6, 8000))
	}

	s.mkdir("xdir")
	s.xattr("xdir", "user.d", []byte("dir"))
}
