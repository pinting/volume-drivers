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

// treeItem is one of a tree: its key, and the lines that btrfs-progs prints of its contents.
type treeItem struct {
	object string
	kind   string
	offset string
	lines  []string
}

// DumpTree returns the lines btrfs-progs prints of a tree ("chunk", "5") of a file system on these devices.
func DumpTree(tree string, devices ...string) ([]string, error) {
	r, err := hostexec.Must(nil, append([]string{"btrfs", "inspect-internal", "dump-tree", "-t", tree}, devices...)...)

	return strings.Split(string(r.Stdout), "\n"), err
}

// CountOrphans counts the files of the file system's main tree that have no name any more, but still their data: the driver
// is to delete them once nobody has them open. After a clean dismount there is none.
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

// DumpStream has btrfs receive read a stream, checksums and all, without receiving it, and returns how many commands
// of each kind it saw.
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

// unescape undoes what btrfs-progs does to print names and values.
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
