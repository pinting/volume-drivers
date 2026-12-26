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

// The manifest: path, type, perm, uid, gid, ino, size, content, xattrs, mtime, links.

// Entry is one manifest line.
type Entry struct {
	Typ     byte // f d l c b p s
	Perm    uint32
	UID     uint32
	GID     uint32
	Size    int64
	Content string // crc32c, or ->target, or major,minor
	Xattrs  string // those of user.* that are extended attributes for Windows, too, sorted
	Mtime   int64
	Nsec    int64 // -1: don't compare
	Ino     uint64
	Links   uint32
}

// Tree is a manifest by path.
type Tree map[string]*Entry

// ParseManifest reads a manifest.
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

// windowsXattrs are where the driver keeps attributes, streams, reparse points and object IDs. It doesn't show them to
// Windows as extended attributes.
var windowsXattrs = regexp.MustCompile(`^user\.(DOSATTRIB=|DosStream\.|SmbReparse=|WindowsObjectId=)`)

// KeepUserXattrs keeps the user.* xattrs of a manifest's xattr field that Windows is shown.
func KeepUserXattrs(field string) string {
	xattrs := strings.Split(field, ";")

	return formatXattrs(slices.DeleteFunc(xattrs, func(xattr string) bool {
		return !strings.HasPrefix(xattr, "user.") || windowsXattrs.MatchString(xattr)
	}))
}

// ReadUserXattrs is a host file's user.* xattrs in the manifest's format.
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
