// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
)

// comparison is for finding the differences between two subvolumes.
type comparison struct {
	got      map[*Node]*Node // maps an expected node to the actual one
	want     map[*Node]*Node // the other way round
	problems []string
}

// Compare returns the differences between s and got, i.e. names, which names are hard links to the
// same file, contents and metadata.
func (s *Subvolume) Compare(got *Subvolume) []string {
	c := &comparison{got: map[*Node]*Node{}, want: map[*Node]*Node{}}

	c.compare("", s.Root, got.Root)

	return c.problems
}

func (c *comparison) report(path, format string, args ...any) {
	c.problems = append(c.problems, "/"+path+": "+fmt.Sprintf(format, args...))
}

func (c *comparison) compare(path string, want, got *Node) {
	if c.got[want] != nil || c.want[got] != nil {
		if c.got[want] != got {
			c.report(path, "other names of the file are linked to it")
		}

		return
	}

	c.got[want] = got
	c.want[got] = want

	if want.Type != got.Type {
		c.report(path, "type %c, should be %c", got.Type, want.Type)

		return
	}

	c.compareNodes(path, want, got)
	c.compareXattrs(path, want.Xattrs, got.Xattrs)

	for name, entry := range want.Entries {
		if got.Entries[name] == nil {
			c.report(path, "no %q", name)

			continue
		}

		c.compare(strings.TrimPrefix(path+"/"+name, "/"), entry, got.Entries[name])
	}

	for name := range got.Entries {
		if want.Entries[name] == nil {
			c.report(path, "unexpected: %q", name)
		}
	}
}

func (c *comparison) compareNodes(path string, want, got *Node) {
	if want.Size != got.Size {
		c.report(path, "%d bytes, should be %d", got.Size, want.Size)
	} else if want.Hash != got.Hash {
		c.report(path, "the content differs")
	}

	if want.Target != got.Target {
		c.report(path, "leads to %q, should to %q", got.Target, want.Target)
	}

	if want.Major != got.Major || want.Minor != got.Minor {
		c.report(path, "device %d:%d, should be %d:%d", got.Major, got.Minor, want.Major, want.Minor)
	}

	if want.Mode != got.Mode && want.Type != 'l' { // the mode of a symlink can't be set
		c.report(path, "mode %o, should be %o", got.Mode, want.Mode)
	}

	if want.UID != got.UID || want.GID != got.GID {
		c.report(path, "owner %d:%d, should be %d:%d", got.UID, got.GID, want.UID, want.GID)
	}

	if want.Mtime != got.Mtime {
		c.report(path, "mtime %q, should be %q", got.Mtime, want.Mtime)
	}
}

func (c *comparison) compareXattrs(path string, want, got map[string]string) {
	for name, value := range want {
		is, ok := got[name]

		if !ok {
			c.report(path, "no xattr %q", name)
		} else if is != value {
			c.report(path, "xattr %q is %q, should be %q", name, is, value)
		}
	}

	for name := range got {
		if _, ok := want[name]; !ok {
			c.report(path, "unexpected xattr %q", name)
		}
	}
}
