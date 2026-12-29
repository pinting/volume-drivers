// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"slices"
	"strings"

	"volume-drivers.test/internal/common/pattern"
)

// treeChanges makes random changes to the files below a directory in the subvolume. There are only
// a few names, so existing and deleted ones keep getting replaced by files and directories.
type treeChanges struct {
	rng    *pattern.Rng
	files  []string
	dirs   []string // the first one is the directory containing everything
	script []string
}

const randomBytes = 1 << 20 // size of rand.bin

func (t *treeChanges) pick(n int) int {
	return int(t.rng.Next() % uint64(n))
}

func (t *treeChanges) pickFile() string {
	return t.files[t.pick(len(t.files))]
}

// pickFolder returns any directory except for the one containing everything.
func (t *treeChanges) pickFolder() string {
	return t.dirs[1+t.pick(len(t.dirs)-1)]
}

func (t *treeChanges) add(format string, args ...any) {
	t.script = append(t.script, fmt.Sprintf(format, args...))
}

func (t *treeChanges) isTaken(path string) bool {
	return slices.Contains(t.files, path) || slices.Contains(t.dirs, path)
}

// findName returns a name that isn't in use. For a move this isn't below what is being moved.
func (t *treeChanges) findName(moving string) string {
	names := []string{"a", "b", "c", "d", "e", "f", "a longer name", "ünicöde"}

	for {
		path := t.dirs[t.pick(len(t.dirs))] + `\` + names[t.pick(len(names))]

		if !t.isTaken(path) && !strings.HasPrefix(path+`\`, moving+`\`) && strings.Count(path, `\`) < 8 {
			return path
		}

		if t.pick(40) == 0 {
			return t.dirs[0] + fmt.Sprintf(`\n%d`, t.rng.Next()%1e9)
		}
	}
}

// replacePath moves a path and everything below it, or removes them if to is "".
func (t *treeChanges) replacePath(path, to string) {
	replace := func(list []string) []string {
		var changed []string

		for _, item := range list {
			if item != path && !strings.HasPrefix(item, path+`\`) {
				changed = append(changed, item)
			} else if to != "" {
				changed = append(changed, to+item[len(path):])
			}
		}

		return changed
	}

	t.files, t.dirs = replace(t.files), replace(t.dirs)
}

// generate returns a script that makes n changes.
func (t *treeChanges) generate(n int) string {
	t.script = nil

	for range n {
		kind := t.pick(100)

		if len(t.files) < 5 || kind < 20 {
			t.createFile()
		} else if len(t.dirs) > 1 && (kind >= 58 && kind < 70 || kind >= 78 && kind < 81) {
			t.changeFolder(kind)
		} else {
			t.changeFile(kind)
		}
	}

	return strings.Join(t.script, "\n")
}

func (t *treeChanges) createFile() {
	path := t.findName("-")

	t.add(`PutData '%s' 0 %d %d`, path, []int{0, 700, 5000, 70000}[t.pick(4)], t.pick(randomBytes/2))

	t.files = append(t.files, path)
}

func (t *treeChanges) changeFolder(kind int) {
	folder := t.pickFolder()

	if kind >= 78 {
		t.add(`DeleteAll '%s'`, folder)
		t.replacePath(folder, "")

		return
	}

	to := t.findName(folder)

	t.add(`MoveTo '%s' '%s'`, folder, to)
	t.replacePath(folder, to)
}

func (t *treeChanges) changeFile(kind int) {
	file := t.pickFile()

	switch {
	case kind < 27:
		folder := t.findName("-")

		t.add(`NewFolder '%s'`, folder)

		t.dirs = append(t.dirs, folder)
	case kind < 40:
		t.add(`PutData '%s' %d %d %d`, file, t.pick(200000), 1+t.pick(20000), t.pick(randomBytes/2))
	case kind < 46:
		t.add(`SetSize '%s' %d`, file, t.pick(100000))
	case kind < 58:
		to := t.findName(file)

		t.add(`MoveTo '%s' '%s'`, file, to)
		t.replacePath(file, to)
	case kind < 78:
		t.add(`DeleteAll '%s'`, file)
		t.replacePath(file, "")
	case kind < 88:
		link := t.findName("-")

		t.add(`HardLink '%s' '%s'`, link, file)

		t.files = append(t.files, link)
	case kind < 92:
		clone := t.findName("-")

		t.add(`CloneTo '%s' '%s'`, file, clone)

		t.files = append(t.files, clone)
	case kind < 96:
		t.add(`SetHidden '%s' $%t`, file, t.pick(2) == 0)
	default:
		t.add(`SetStream '%s' 's' '%d'`, file, t.rng.Next())
	}
}
