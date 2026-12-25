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

// tryOp records an operation whose outcome depends on remaining space and is settled
// from e4walk's output.
type tryOp struct {
	line  int
	apply func(ok bool)
}

func (m *model) dirOf(base string) (string, *mnode) {
	p := m.pick(dirs)

	if p == "" || m.r.Intn(4) == 0 {
		p = base
	}

	_, d, _ := m.lookup(p)

	if d == nil {
		return "", m.root
	}

	return p, d
}

// gen appends one random operation to the script, updating the model when its outcome is
// certain (try lines are settled in settle).
func (m *model) gen(sc *[]string, tries *[]tryOp, base string) {
	add := func(s string) { *sc = append(*sc, s) }
	addTry := func(s string, f func(bool)) {
		*sc = append(*sc, "try "+s)
		*tries = append(*tries, tryOp{len(*sc), f})
	}

	switch k := m.r.Intn(100); {
	case k < 10: // mkdir
		p, d := m.dirOf(base)
		name := m.newName(d)

		add(fmt.Sprintf("mkdir %s 755", join(p, name)))

		d.children[name] = newDir(0755)
	case k < 22: // create
		p, d := m.dirOf(base)
		name := m.newName(d)

		add(fmt.Sprintf("create %s 644", join(p, name)))

		d.children[name] = &mnode{typ: 'f', perm: 0644, uid: 1000, gid: 1000, xattrs: map[string][]byte{}, names: 1}
	case k < 40: // write
		m.genWrite(add)
	case k < 46: // truncate
		m.genTruncate(add)
	case k < 50: // fallocate
		m.genFallocate(add)
	case k < 54: // symlink
		m.genSymlink(add, base, false)
	case k < 55: // an empty file becomes a symlink (Windows' mklink)
		m.genSymlink(add, base, true)
	case k < 56: // device nodes
		m.genDevice(add, base)
	case k < 61: // link
		m.genLink(add, base)
	case k < 69: // unlink
		m.genUnlink(add, base)
	case k < 78: // rename
		m.genRename(add, base)
	case k < 86: // xattrs
		m.genXattr(addTry)
	case k < 92: // attributes
		m.genAttr(add, addTry)
	case k < 95: // release a held file
		if held := slices.Sorted(maps.Keys(m.held)); len(held) > 0 {
			p := held[m.r.Intn(len(held))]

			add("release " + p)
			m.release(p)
		}
	case k < 97:
		add("commit")
	default: // errors the model knows
		m.genExpectedError(add, base)
	}
}

func (m *model) genSymlink(add func(string), base string, viaCreate bool) {
	p, d := m.dirOf(base)
	name := m.newName(d)
	tl := 1 + m.r.Intn(80)

	if m.r.Intn(4) == 0 {
		tl = 1 + m.r.Intn(m.slowLnk)
	}

	b := make([]byte, tl)
	alpha := "abcdefghij/._"

	if viaCreate {
		alpha = "klmnop/._"
	}

	for i := range b {
		b[i] = alpha[m.r.Intn(len(alpha))]
	}

	if viaCreate {
		add(fmt.Sprintf("create %s 644", join(p, name)))

		if m.r.Intn(3) == 0 && m.extents {
			add(fmt.Sprintf("falloc %s 0 %d 1", join(p, name), 1+m.r.Intn(5*m.bs)))
		}

		add(fmt.Sprintf("mksym %s %s", join(p, name), b))
	} else {
		add(fmt.Sprintf("symlink %s %s", join(p, name), b))
	}

	d.children[name] = &mnode{typ: 'l', perm: 0777, uid: 1000, gid: 1000, target: string(b), xattrs: map[string][]byte{}, names: 1}
}

func (m *model) genDevice(add func(string), base string) {
	if !m.devices {
		return
	}

	p, d := m.dirOf(base)
	name := m.newName(d)
	t := "cbps"[m.r.Intn(4)]
	maj, min := m.r.Intn(4096), m.r.Intn(1<<20)

	if t == 'p' || t == 's' {
		maj, min = 0, 0
	}

	add(fmt.Sprintf("mknod %s %c %d %d", join(p, name), t, maj, min))

	d.children[name] = &mnode{typ: t, perm: 0644, uid: 1000, gid: 1000, major: maj, minor: min, xattrs: map[string][]byte{}, names: 1}
}

func (m *model) genLink(add func(string), base string) {
	src := m.pick(func(n *mnode) bool { return n.typ != 'd' })

	if src == "" {
		return
	}

	_, n, _ := m.lookup(src)
	p, d := m.dirOf(base)
	name := m.newName(d)

	if victim := m.victim(d, n); victim != "" && m.r.Intn(3) == 0 {
		add(fmt.Sprintf("link %s %s replace", src, join(p, victim)))

		old := d.children[victim]

		if old == n {
			return // two names of one inode: nothing happens
		}

		m.dropName(old)

		name = victim
	} else {
		add(fmt.Sprintf("link %s %s", src, join(p, name)))
	}

	d.children[name] = n
	n.names++
}

// victim picks a name in d that n may replace ("": there's none).
func (m *model) victim(d, n *mnode) string {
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

	return cands[m.r.Intn(len(cands))]
}

// dropName takes one name from n.
func (m *model) dropName(n *mnode) {
	n.names--

	if n.names == 0 && !m.isHeld(n) {
		m.used -= int64(len(n.data))
	}
}

func (m *model) genUnlink(add func(string), base string) {
	p := m.pick(func(n *mnode) bool { return n.typ != 'd' || len(n.children) == 0 })

	if p == "" || p == base {
		return
	}

	dir, n, name := m.lookup(p)

	if n.typ == 'd' && n.foreign {
		return
	}

	if n.typ == 'f' && m.r.Intn(4) == 0 && len(m.held) < 32 {
		add("hold " + p)

		m.held[p] = n
	}

	add("unlink " + p)
	delete(dir.children, name)

	if n.typ != 'd' {
		m.dropName(n)
	}
}

func (m *model) genRename(add func(string), base string) {
	src := m.pick(func(n *mnode) bool { return !n.foreign })

	if src == "" || src == base {
		return
	}

	sdir, sn, sname := m.lookup(src)
	p, d := m.dirOf(base)

	if sn.typ == 'd' && isBelow(m, src, p) {
		add(fmt.Sprintf("expect INVAL\nrename %s %s", src, join(p, "x")))

		return
	}

	name := m.newName(d)
	var victim *mnode

	if m.r.Intn(3) == 0 {
		if v := m.victim(d, sn); v != "" {
			name, victim = v, d.children[v]
		}
	}

	if victim != nil && victim.typ != 'd' && sn.typ != 'd' && sdir == d && sname == name {
		return
	}

	add(fmt.Sprintf("rename %s %s", src, join(p, name)))

	if victim != nil && victim == sn {
		return // two names of one inode: nothing happens
	}

	delete(sdir.children, sname)

	if victim != nil && victim.typ != 'd' {
		m.dropName(victim)
	}

	d.children[name] = sn
}

func (m *model) genExpectedError(add func(string), base string) {
	p := m.pick(anyNode)

	if p == "" {
		return
	}

	switch m.r.Intn(4) {
	case 0:
		add("expect EXIST\nmkdir " + p + " 755")
	case 1:
		add("expect NOENT\nunlink " + join(base, "no-such-name"))
	case 2:
		_, n, _ := m.lookup(p)

		if n.typ == 'd' && len(n.children) > 0 && !n.foreign {
			add("expect NOTEMPTY\nunlink " + p)
		}
	default:
		dp, _ := m.dirOf(base)

		add("expect NAMETOOLONG\ncreate " + join(dp, strings.Repeat("z", 256)) + " 644")
	}
}

// lineNumbers gives the last line of each entry of a script, both counted from 1.
func lineNumbers(sc []string) []int {
	lineOf := []int{0}

	for _, s := range sc {
		lineOf = append(lineOf, lineOf[len(lineOf)-1]+strings.Count(s, "\n")+1)
	}

	return lineOf
}

// settle applies try outcomes from a run's output to the model.
func settle(t *testing.T, sc []string, tries []tryOp, out string) {
	t.Helper()

	results := map[int]bool{}

	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)

		if len(f) == 3 && f[0] == "try" {
			n, _ := strconv.Atoi(f[1])
			results[n] = f[2] == "OK"
		}
	}

	lineOf := lineNumbers(sc)

	for _, tr := range tries {
		ok, seen := results[lineOf[tr.line]]

		if !seen {
			t.Fatalf("no result for try line %d", lineOf[tr.line])
		}

		tr.apply(ok)
	}
}
