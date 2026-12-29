// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// tryOp is an operation whose result depends on the remaining space, and is only known from
// e4walk's output.
type tryOp struct {
	line  int
	apply func(ok bool)
}

func (m *model) pickFolder(base string) (string, *node) {
	p := m.pickPath(isFolder)

	if p == "" || m.random.Intn(4) == 0 {
		p = base
	}

	_, d, _ := m.lookup(p)

	if d == nil {
		return "", m.root
	}

	return p, d
}

// generate appends a random operation to the script. If the result is certain it also updates the
// model. Otherwise it's a try line, which gets applied by settleTries.
func (m *model) generate(script *[]string, tries *[]tryOp, base string) {
	add := func(entry string) {
		*script = append(*script, entry)
	}

	addTry := func(entry string, apply func(bool)) {
		*script = append(*script, "try "+entry)
		*tries = append(*tries, tryOp{line: len(*script), apply: apply})
	}

	switch k := m.random.Intn(100); {
	case k < 10:
		m.addFolder(add, base)
	case k < 22:
		m.addFile(add, base)
	case k < 40:
		m.addWrite(add)
	case k < 46:
		m.addTruncate(add)
	case k < 50:
		m.addFallocate(add)
	case k < 55:
		m.addSymlink(add, base, k == 54)
	case k < 56:
		m.addDevice(add, base)
	case k < 61:
		m.addLink(add, base)
	case k < 69:
		m.addUnlink(add, base)
	case k < 78:
		m.addRename(add, base)
	case k < 86:
		m.addXattr(addTry)
	case k < 92:
		m.addAttributes(add, addTry)
	case k < 95:
		m.addRelease(add)
	case k < 97:
		add("commit")
	default: // errors that the model can predict
		m.addExpectedError(add, base)
	}
}

func (m *model) addFolder(add func(string), base string) {
	path, folder := m.pickFolder(base)
	name := m.findName(folder)

	add(fmt.Sprintf("mkdir %s 755", joinPath(path, name)))

	folder.children[name] = newFolder(0o755)
}

func (m *model) addFile(add func(string), base string) {
	path, folder := m.pickFolder(base)
	name := m.findName(folder)

	add(fmt.Sprintf("create %s 644", joinPath(path, name)))

	folder.children[name] = newNode('f')
}

func (m *model) addRelease(add func(string)) {
	held := slices.Sorted(maps.Keys(m.held))

	if len(held) == 0 {
		return
	}

	path := held[m.random.Intn(len(held))]

	add("release " + path)
	m.release(path)
}

// addSymlink creates a symlink. If viaFile is set it first creates an empty file and then converts
// it, as Windows' mklink does.
func (m *model) addSymlink(add func(string), base string, viaFile bool) {
	path, folder := m.pickFolder(base)
	name := m.findName(folder)
	path = joinPath(path, name)
	length := 1 + m.random.Intn(80)

	if m.random.Intn(4) == 0 {
		length = 1 + m.random.Intn(m.targetMax)
	}

	link := newNode('l')
	link.perm = 0o777

	if viaFile {
		link.target = m.createText("klmnop/._", length)

		add(fmt.Sprintf("create %s 644", path))

		if m.random.Intn(3) == 0 && m.extents {
			add(fmt.Sprintf("falloc %s 0 %d 1", path, 1+m.random.Intn(5*m.blockSize)))
		}

		add(fmt.Sprintf("mksym %s %s", path, link.target))
	} else {
		link.target = m.createText("abcdefghij/._", length)

		add(fmt.Sprintf("symlink %s %s", path, link.target))
	}

	folder.children[name] = link
}

func (m *model) addDevice(add func(string), base string) {
	if !m.devices {
		return
	}

	path, folder := m.pickFolder(base)
	name := m.findName(folder)
	device := newNode("cbps"[m.random.Intn(4)])
	device.major, device.minor = m.random.Intn(4096), m.random.Intn(1<<20)

	if device.typ == 'p' || device.typ == 's' {
		device.major, device.minor = 0, 0
	}

	add(fmt.Sprintf("mknod %s %c %d %d", joinPath(path, name), device.typ, device.major, device.minor))

	folder.children[name] = device
}

func (m *model) addLink(add func(string), base string) {
	source := m.pickPath(func(n *node) bool { return n.typ != 'd' })

	if source == "" {
		return
	}

	_, n, _ := m.lookup(source)
	path, folder := m.pickFolder(base)
	name := m.findName(folder)
	victim := m.pickVictim(folder, n)

	if victim == "" || m.random.Intn(3) != 0 {
		add(fmt.Sprintf("link %s %s", source, joinPath(path, name)))
	} else {
		add(fmt.Sprintf("link %s %s replace", source, joinPath(path, victim)))

		if folder.children[victim] == n {
			return // if these are two names of the same inode nothing happens
		}

		m.dropName(folder.children[victim])

		name = victim
	}

	folder.children[name] = n
	n.names++
}

// pickVictim returns a name in d that can be replaced by n, or "" if there isn't one.
func (m *model) pickVictim(d, n *node) string {
	var cands []string

	for name, c := range d.children {
		if c.foreign || (c.typ == 'd') != (n.typ == 'd') || (c.typ == 'd' && (c == n || len(c.children) > 0)) {
			continue
		}

		cands = append(cands, name)
	}

	if len(cands) == 0 {
		return ""
	}

	sort.Strings(cands)

	return cands[m.random.Intn(len(cands))]
}

// dropName removes one of the names of n.
func (m *model) dropName(n *node) {
	n.names--

	if n.names == 0 && !m.isHeld(n) {
		m.used -= int64(len(n.data))
	}
}

func (m *model) addUnlink(add func(string), base string) {
	p := m.pickPath(func(n *node) bool { return n.typ != 'd' || len(n.children) == 0 })

	if p == "" || p == base {
		return
	}

	dir, n, name := m.lookup(p)

	if n.typ == 'd' && n.foreign {
		return
	}

	if n.typ == 'f' && m.random.Intn(4) == 0 && len(m.held) < 32 {
		add("hold " + p)

		m.held[p] = n
	}

	add("unlink " + p)
	delete(dir.children, name)

	if n.typ != 'd' {
		m.dropName(n)
	}
}

func (m *model) addRename(add func(string), base string) {
	src := m.pickPath(func(n *node) bool { return !n.foreign })

	if src == "" || src == base {
		return
	}

	sdir, sn, sname := m.lookup(src)
	p, d := m.pickFolder(base)

	if sn.typ == 'd' && isBelow(src, p) {
		add(fmt.Sprintf("expect INVAL\nrename %s %s", src, joinPath(p, "x")))

		return
	}

	name := m.findName(d)
	var victim *node

	if m.random.Intn(3) == 0 {
		if v := m.pickVictim(d, sn); v != "" {
			name, victim = v, d.children[v]
		}
	}

	if victim != nil && victim.typ != 'd' && sn.typ != 'd' && sdir == d && sname == name {
		return
	}

	add(fmt.Sprintf("rename %s %s", src, joinPath(p, name)))

	if victim != nil && victim == sn {
		return // if these are two names of the same inode nothing happens
	}

	delete(sdir.children, sname)

	if victim != nil && victim.typ != 'd' {
		m.dropName(victim)
	}

	d.children[name] = sn
}

func (m *model) addExpectedError(add func(string), base string) {
	p := m.pickPath(isAny)

	if p == "" {
		return
	}

	switch m.random.Intn(4) {
	case 0:
		add("expect EXIST\nmkdir " + p + " 755")
	case 1:
		add("expect NOENT\nunlink " + joinPath(base, "no-such-name"))
	case 2:
		_, n, _ := m.lookup(p)

		if n.typ == 'd' && len(n.children) > 0 && !n.foreign {
			add("expect NOTEMPTY\nunlink " + p)
		}
	default:
		dp, _ := m.pickFolder(base)

		add("expect NAMETOOLONG\ncreate " + joinPath(dp, strings.Repeat("z", 256)) + " 644")
	}
}

// countLines returns the number of the last line of each entry in a script. Both start at 1.
func countLines(sc []string) []int {
	lineOf := []int{0}

	for _, s := range sc {
		lineOf = append(lineOf, lineOf[len(lineOf)-1]+strings.Count(s, "\n")+1)
	}

	return lineOf
}

// settleTries applies the results of try lines in the output to the model.
func settleTries(t *testing.T, sc []string, tries []tryOp, out string) {
	t.Helper()

	results := map[int]bool{}

	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)

		if len(f) == 3 && f[0] == "try" {
			n, _ := strconv.Atoi(f[1])
			results[n] = f[2] == "OK"
		}
	}

	lineOf := countLines(sc)

	for _, tr := range tries {
		ok, seen := results[lineOf[tr.line]]

		if !seen {
			t.Fatalf("no result for try line %d", lineOf[tr.line])
		}

		tr.apply(ok)
	}
}
