// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package ext4img makes the ext4 test images: a source tree with the cases ext4 must get
// right (sizes around block boundaries, holes, deep extent trees, files over 4 GiB,
// symlinks, hard links, FIFOs, unicode and long names, xattrs), a matrix of mkfs.ext4
// profiles over it, and the manifest format of e4walk (the core built for the host),
// which the guest's e4diag walk writes too. The host unit tests and the VM tests share it.
package ext4img

import (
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
func CrcOf(b []byte) string { return fmt.Sprintf("%08x", crc32.Checksum(b, castag)) }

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

type srcErr struct{ err error }

// MakeSource writes the tree mkfs.ext4 -d copies.
func MakeSource(root string, o Opts) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(srcErr); ok {
				err = e.err
				return
			}
			panic(r)
		}
	}()
	must := func(err error) {
		if err != nil {
			panic(srcErr{err})
		}
	}
	write := func(p string, data []byte) {
		full := filepath.Join(root, p)
		must(os.MkdirAll(filepath.Dir(full), 0o755))
		must(os.WriteFile(full, data, 0o644))
	}
	must(os.MkdirAll(root, 0o755))
	write("a.txt", []byte("hello\n"))
	write("empty", nil)
	write("tiny", []byte("x"))
	write("fifty", Pattern(1, 50))   // fits inline (60 bytes)
	write("seventy", Pattern(2, 70)) // doesn't
	for i, n := range []int{511, 512, 513, 1023, 1024, 1025, 4095, 4096, 4097, 65535, 65536, 65537} {
		write(fmt.Sprintf("sizes/s%d", n), Pattern(10+i, n))
	}
	write("dir/sub/deep/file.bin", Pattern(3, 300000))
	write("big5m", Pattern(4, 5<<20))
	must(os.MkdirAll(filepath.Join(root, "emptydir"), 0o755))
	// holes
	sp := filepath.Join(root, "sparse")
	f, err := os.Create(sp)
	must(err)
	_, err = f.WriteAt([]byte("start"), 0)
	must(err)
	_, err = f.WriteAt([]byte("middle"), 3<<20)
	must(err)
	_, err = f.WriteAt([]byte("end"), 10<<20)
	must(err)
	must(f.Close())
	// fragmented: data in every other 4 KiB block (many extents: a deeper extent tree)
	f, err = os.Create(filepath.Join(root, "frag"))
	must(err)
	for i := 0; i < 1200; i++ {
		_, err = f.WriteAt(Pattern(100+i, 4096), int64(i)*8192)
		must(err)
	}
	must(f.Close())
	// over 4 GiB, mostly a hole (triple indirect blocks with 1 KiB blocks)
	f, err = os.Create(filepath.Join(root, "huge"))
	must(err)
	_, err = f.WriteAt([]byte("head"), 0)
	must(err)
	_, err = f.WriteAt([]byte("tail"), 5<<30)
	must(err)
	must(f.Close())
	// links
	must(os.Symlink("a.txt", filepath.Join(root, "short")))
	must(os.Symlink(strings.Repeat("x", 100)+"/long/target/path", filepath.Join(root, "longlink")))
	must(os.Symlink(strings.Repeat("y", 1000), filepath.Join(root, "verylonglink")))
	must(os.Link(filepath.Join(root, "dir/sub/deep/file.bin"), filepath.Join(root, "hard")))
	must(syscall.Mkfifo(filepath.Join(root, "fifo"), 0o640))
	// names
	write("ünïcødé ✓ 日本語 🎉", []byte("u"))
	write(strings.Repeat("n", 255), []byte("255"))
	write("UPPER", []byte("upper"))
	write("upper", []byte("lower"))
	write("with space.and.dots...", []byte("d"))
	write("perm/ro", []byte("ro"))
	must(os.Chmod(filepath.Join(root, "perm/ro"), 0o444))
	write("perm/exec", []byte("#!/bin/sh\n"))
	must(os.Chmod(filepath.Join(root, "perm/exec"), 0o755))
	for i := 0; i < o.SmallFiles; i++ {
		write(fmt.Sprintf("big/file_%d", i), []byte(strconv.Itoa(i)))
	}
	for i := 0; i < o.LongNames; i++ {
		write(fmt.Sprintf("long/%0200d", i), nil)
	}
	if o.Casefold {
		write("cf/Hello.txt", []byte("hi"))
		write("cf/STRASSE", []byte("s"))
		write("cf/ÉCOLE", []byte("e"))
		for i := 0; i < 400; i++ {
			write(fmt.Sprintf("cf/Mixed_Case_%d", i), nil)
		}
	}
	if !o.NoXattr {
		x := filepath.Join(root, "xattrs")
		must(os.WriteFile(x, []byte("x"), 0o644))
		must(syscall.Setxattr(x, "user.small", []byte("v"), 0))
		must(syscall.Setxattr(x, "user.medium", Pattern(5, 200), 0))
		must(syscall.Setxattr(x, "user.empty", nil, 0))
		if o.BigXattr {
			must(syscall.Setxattr(x, "user.big", Pattern(6, 8000), 0))
		}
		must(os.MkdirAll(filepath.Join(root, "xdir"), 0o755))
		must(syscall.Setxattr(filepath.Join(root, "xdir"), "user.d", []byte("dir"), 0))
	}
	return nil
}
