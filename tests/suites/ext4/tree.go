// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

// readHostTree reads a file system with the driver's code on the host.
func readHostTree(c *harness.Ctx, img string, sector int) ext4img.Tree {
	result, err := hostexec.Must(nil, findWalker(c), "-s", strconv.Itoa(max(sector, 512)), img, "walk")

	c.Must(err, "walking %s on the host", img)

	tree, err := ext4img.ParseManifest(string(result.Stdout))

	c.Must(err, "parsing e4walk manifest for %s", img)

	return tree
}

// readGuestTree reads a volume in Windows.
func readGuestTree(c *harness.Ctx, letter string) ext4img.Tree {
	root := letter + `:\`
	tree, err := ext4fs.ReadGuestTree(c.Guest, root)

	c.Must(err, "walking %s in guest", root)

	return tree
}

func checkTree(c *harness.Ctx, what string, want, got ext4img.Tree) {
	differences := compareTrees(want, got)

	c.Expect(len(differences) == 0, "%s: %d manifest difference(s):\n%s",
		what, len(differences), report.Head(strings.Join(differences, "\n"), 4000))
}

func compareTrees(want, got ext4img.Tree) []string {
	var differences []string

	for path, entry := range want {
		other, found := got[path]

		if !found {
			differences = append(differences, "missing: "+path)
		} else if items := compareEntries(entry, other); len(items) > 0 {
			differences = append(differences, path+": "+strings.Join(items, ", "))
		}
	}

	for path := range got {
		top, _, _ := strings.Cut(path, "/")

		if _, found := want[path]; !found && top != "lost+found" && top != "$RECYCLE.BIN" {
			differences = append(differences, "extra: "+path)
		}
	}

	slices.Sort(differences)

	return differences
}

func compareEntries(want, got *ext4img.Entry) []string {
	var items []string

	add := func(format string, args ...any) { items = append(items, fmt.Sprintf(format, args...)) }

	if got.Typ != want.Typ {
		add("type %c != %c", got.Typ, want.Typ)
	}

	if got.Perm != want.Perm || got.UID != want.UID || got.GID != want.GID {
		add("mode/owner %04o %d:%d != %04o %d:%d", got.Perm, got.UID, got.GID, want.Perm, want.UID, want.GID)
	}

	if got.Ino != want.Ino {
		add("inode %d != %d", got.Ino, want.Ino)
	}

	// (Windows is told that links have no size, as they have none on NTFS)
	if want.Typ != 'd' && want.Typ != 'l' && got.Size != want.Size {
		add("size %d != %d", got.Size, want.Size)
	}

	if want.Typ != 'd' && got.Links != want.Links {
		add("links %d != %d", got.Links, want.Links)
	}

	if got.Content != want.Content {
		add("content %s != %s", report.Head(got.Content, 80), report.Head(want.Content, 80))
	}

	if got.Xattrs != want.Xattrs {
		add("EAs %s != %s", report.Head(got.Xattrs, 200), report.Head(want.Xattrs, 200))
	}

	// Windows cannot represent timestamps before 1601; WinExt4 clamps those.
	if ticks := countTicks(want); ticks >= -116444736000000000 && countTicks(got) != ticks {
		add("mtime %d.%09d != %d.%09d", got.Mtime, got.Nsec, want.Mtime, want.Nsec)
	}

	return items
}

// countTicks returns when an entry was changed in Windows' units of 100 ns, since 1970.
func countTicks(entry *ext4img.Entry) int64 {
	return entry.Mtime*10000000 + entry.Nsec/100
}
