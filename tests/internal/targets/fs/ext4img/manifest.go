// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4img

import (
	"bufio"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// The manifest: path, type, perm, uid, gid, ino, size, content, xattrs, mtime, links.

// Entry is one manifest line.
type Entry struct {
	Typ     byte // f d l c b p s
	Perm    uint32
	UID     uint32
	GID     uint32
	Size    int64
	Content string // crc32c, or ->target, or major,minor
	Xattrs  string // user.* only, sorted
	Mtime   int64
	Nsec    int64 // -1: don't compare
	Ino     uint64
	Links   uint32
}

// Tree is a manifest by path.
type Tree map[string]*Entry

// Parse reads a manifest.
func Parse(out string) (Tree, error) {
	tr := Tree{}
	sc := bufio.NewScanner(strings.NewReader(out))

	sc.Buffer(make([]byte, 1<<20), 1<<20)

	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")

		if line == "" {
			continue
		}

		f := strings.Split(line, "\t")

		if len(f) != 11 {
			return nil, fmt.Errorf("bad manifest line %q", line)
		}

		perm, _ := strconv.ParseUint(f[2], 8, 32)
		uid, _ := strconv.ParseUint(f[3], 10, 32)
		gid, _ := strconv.ParseUint(f[4], 10, 32)
		ino, _ := strconv.ParseUint(f[5], 10, 64)
		size, _ := strconv.ParseInt(f[6], 10, 64)
		sec, nsec, _ := strings.Cut(f[9], ".")
		s, _ := strconv.ParseInt(sec, 10, 64)
		ns, _ := strconv.ParseInt(nsec, 10, 64)
		links, _ := strconv.ParseUint(f[10], 10, 32)
		tr[f[0]] = &Entry{Typ: f[1][0], Perm: uint32(perm), UID: uint32(uid), GID: uint32(gid), Ino: ino, Size: size,
			Content: f[7], Xattrs: UserOnly(f[8]), Mtime: s, Nsec: ns, Links: uint32(links)}
	}

	return tr, sc.Err()
}

// UserOnly keeps the user.* xattrs of a manifest's xattr field.
func UserOnly(x string) string {
	if x == "-" {
		return x
	}

	var keep []string

	for _, a := range strings.Split(x, ";") {
		if strings.HasPrefix(a, "user.") {
			keep = append(keep, a)
		}
	}

	if len(keep) == 0 {
		return "-"
	}

	return strings.Join(keep, ";")
}

// UserXattrs is a host file's user.* xattrs in the manifest's format.
func UserXattrs(p string) string {
	buf := make([]byte, 65536)
	n, err := syscall.Listxattr(p, buf)

	if err != nil || n == 0 {
		return "-"
	}

	var names []string

	for _, name := range strings.Split(string(buf[:n]), "\x00") {
		if !strings.HasPrefix(name, "user.") {
			continue
		}

		v := make([]byte, 65536)
		vn, err := syscall.Getxattr(p, name, v)

		if err != nil {
			continue
		}

		names = append(names, fmt.Sprintf("%s=%d:%s", name, vn, CrcOf(v[:vn])))
	}

	if len(names) == 0 {
		return "-"
	}

	sort.Strings(names)

	return strings.Join(names, ";")
}
