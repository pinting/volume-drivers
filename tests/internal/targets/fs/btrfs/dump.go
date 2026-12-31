// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
)

var itemRE = regexp.MustCompile(`^\titem \d+ key \((\S+) (\S+) (\S+)\)`)

// treeItem is an item in a tree, consisting of its key and the lines printed by btrfs-progs for its
// contents.
type treeItem struct {
	object string
	kind   string
	offset string
	lines  []string
}

// DumpTree returns the lines printed by btrfs-progs for a tree ("chunk", "5") of the filesystem on
// these devices.
func DumpTree(tree string, devices ...string) ([]string, error) {
	r, err := hostexec.Must(nil, append([]string{"btrfs", "inspect-internal", "dump-tree", "-t", tree}, devices...)...)

	return strings.Split(string(r.Stdout), "\n"), err
}

// CountOrphans returns the number of files in the main tree that have been deleted but still have
// their data. The driver is supposed to delete these once nobody has them open. There shouldn't be
// any after a normal dismount.
func CountOrphans(img string) (int, error) {
	items, err := dumpItems("5", img)

	if err != nil {
		return 0, err
	}

	if len(items) == 0 {
		return 0, fmt.Errorf("btrfs-progs printed no items of the main tree of %s", img)
	}

	count := 0

	for _, item := range items {
		if item.object == "ORPHAN" {
			count++
		}
	}

	return count, nil
}

// DumpStream makes btrfs receive parse a stream and verify its checksums, without actually
// receiving it. It returns the number of commands of each type.
func DumpStream(path string) (Commands, error) {
	r, err := hostexec.Must(nil, "btrfs", "receive", "--dump", "-f", path)

	if err != nil {
		return nil, err
	}

	commands := Commands{}

	for _, line := range strings.Split(string(r.Stdout), "\n") {
		if fields := strings.Fields(line); len(fields) > 0 {
			commands[fields[0]]++
		}
	}

	return commands, nil
}

func dumpItems(tree string, devices ...string) ([]treeItem, error) {
	lines, err := DumpTree(tree, devices...)

	if err != nil {
		return nil, err
	}

	var items []treeItem

	for _, line := range lines {
		if found := itemRE.FindStringSubmatch(line); found != nil {
			items = append(items, treeItem{object: found[1], kind: found[2], offset: found[3]})
		} else if len(items) > 0 {
			last := &items[len(items)-1]
			last.lines = append(last.lines, line)
		}
	}

	return items, nil
}

// unescape reverses the escaping that btrfs-progs uses when printing names and values.
func unescape(text string) string {
	var out strings.Builder

	for i := 0; i < len(text); i++ {
		if text[i] != '\\' || i+1 == len(text) {
			out.WriteByte(text[i])

			continue
		}

		i++

		if at := strings.IndexByte("abefnrtv", text[i]); at >= 0 {
			out.WriteByte("\a\b\x1b\f\n\r\t\v"[at])
		} else if octal, ok := parseOctal(text[i:]); ok {
			out.WriteByte(octal)

			i += 2
		} else {
			out.WriteByte(text[i])
		}
	}

	return out.String()
}

func parseOctal(text string) (byte, bool) {
	if len(text) < 3 {
		return 0, false
	}

	value, err := strconv.ParseUint(text[:3], 8, 8)

	return byte(value), err == nil
}

// ReadFeatures returns the names of the features that a system has to know to mount the filesystem,
// each followed by a space.
func ReadFeatures(img string) (string, error) {
	r, err := hostexec.Must(nil, "btrfs", "inspect-internal", "dump-super", img)

	if err != nil {
		return "", err
	}

	_, rest, _ := strings.Cut(string(r.Stdout), "incompat_flags")
	rest, _, found := strings.Cut(rest, ")")

	if !found {
		return "", fmt.Errorf("btrfs-progs' dump of the superblock isn't understood: %s", r.Stdout)
	}

	return strings.NewReplacer("|", " ", "\n", " ", "\t", " ").Replace(rest) + " ", nil
}
