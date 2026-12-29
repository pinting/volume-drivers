// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4img

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// The fields of a manifest are path, type, permissions, uid, gid, inode, size, content, xattrs,
// mtime, links.

// Entry is a line in the manifest.
type Entry struct {
	Typ     byte // f d l c b p s
	Perm    uint32
	UID     uint32
	GID     uint32
	Size    int64
	Content string // CRC32C, "->" and the target, or major,minor
	Xattrs  string // sorted, with only those in user.* that Windows sees as extended attributes
	Mtime   int64
	Nsec    int64 // -1 if it shouldn't be compared
	Ino     uint64
	Links   uint32
}

// Tree maps paths to the entries of a manifest.
type Tree map[string]*Entry

// ParseManifest parses a manifest.
func ParseManifest(text string) (Tree, error) {
	tree := Tree{}

	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")

		if line == "" {
			continue
		}

		fields := strings.Split(line, "\t")

		if len(fields) != 11 {
			return nil, fmt.Errorf("bad manifest line %q", line)
		}

		entry, err := parseEntry(fields)

		if err != nil {
			return nil, fmt.Errorf("manifest line %q: %w", line, err)
		}

		tree[fields[0]] = entry
	}

	return tree, nil
}

func parseEntry(fields []string) (*Entry, error) {
	entry := &Entry{
		Typ:     fields[1][0],
		Content: fields[7],
		Xattrs:  KeepUserXattrs(fields[8]),
	}

	_, err := fmt.Sscanf(strings.Join(slices.Concat(fields[2:7], fields[9:]), " "), "%o %d %d %d %d %d.%d %d",
		&entry.Perm, &entry.UID, &entry.GID, &entry.Ino, &entry.Size, &entry.Mtime, &entry.Nsec, &entry.Links)

	return entry, err
}

// windowsXattrs matches the xattrs used by the driver for attributes, streams, reparse points and
// object IDs. Windows doesn't see these as extended attributes.
var windowsXattrs = regexp.MustCompile(`^user\.(DOSATTRIB=|DosStream\.|SmbReparse=|WindowsObjectId=)`)

// KeepUserXattrs returns those of the xattrs in this field that are visible to Windows as extended
// attributes.
func KeepUserXattrs(field string) string {
	xattrs := strings.Split(field, ";")

	return formatXattrs(slices.DeleteFunc(xattrs, func(xattr string) bool {
		return !strings.HasPrefix(xattr, "user.") || windowsXattrs.MatchString(xattr)
	}))
}

// ReadUserXattrs returns the user.* xattrs of a file on the host in the format used in the
// manifest.
func ReadUserXattrs(path string) string {
	list := make([]byte, 64<<10)
	n, err := syscall.Listxattr(path, list)

	if err != nil {
		return "-"
	}

	var xattrs []string

	for _, name := range strings.Split(string(list[:n]), "\x00") {
		if !strings.HasPrefix(name, "user.") {
			continue
		}

		value := make([]byte, 64<<10)

		if size, err := syscall.Getxattr(path, name, value); err == nil {
			xattrs = append(xattrs, fmt.Sprintf("%s=%d:%s", name, size, ComputeCRC(value[:size])))
		}
	}

	slices.Sort(xattrs)

	return formatXattrs(xattrs)
}

func formatXattrs(xattrs []string) string {
	if len(xattrs) == 0 {
		return "-"
	}

	return strings.Join(xattrs, ";")
}
