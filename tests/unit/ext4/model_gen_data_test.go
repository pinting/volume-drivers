// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"strings"
)

func (m *model) genWrite(add func(string)) {
	p := m.pick(files)

	if p == "" {
		return
	}

	_, f, _ := m.lookup(p)
	size := int64(len(f.data))
	var off, n int64

	switch m.r.Intn(6) {
	case 0, 1:
		off = size // append
	case 2:
		if size > 0 {
			off = m.r.Int63n(size) // overwrite
		}
	case 3:
		off = size + int64(m.r.Intn(4*m.bs)) + 1 // a hole
	case 4:
		off = int64(m.r.Intn(64)) * int64(m.bs) // block aligned
	default:
		off = int64(m.r.Intn(1 << 20))
	}

	switch m.r.Intn(8) {
	case 0:
		n = int64(m.r.Intn(3 << 20))
	case 1, 2:
		n = int64(m.bs) * int64(1+m.r.Intn(16))
	default:
		n = int64(1 + m.r.Intn(9000))
	}

	if m.used+n+off-size > m.maxData {
		return
	}

	seed := m.r.Uint32() & 0xffffff

	add(fmt.Sprintf("write %s %d %d %d", p, off, n, seed))

	if int64(len(f.data)) < off+n {
		m.used += off + n - int64(len(f.data))
		f.data = append(f.data, make([]byte, off+n-int64(len(f.data)))...)
	}

	for i := int64(0); i < n; i++ {
		f.data[off+i] = pat(seed, uint64(off+i))
	}
}

func (m *model) genTruncate(add func(string)) {
	p := m.pick(files)

	if p == "" {
		return
	}

	_, f, _ := m.lookup(p)
	size := int64(len(f.data))
	var ns int64

	switch m.r.Intn(4) {
	case 0:
		ns = 0
	case 1:
		if size > 0 {
			ns = m.r.Int63n(size)
		}
	default:
		ns = size + int64(m.r.Intn(1<<20))
	}

	if m.used+ns-size > m.maxData {
		return
	}

	add(fmt.Sprintf("trunc %s %d", p, ns))

	f.mtime = 0 // truncation sets it

	if ns < size {
		f.data = f.data[:ns]
	} else {
		f.data = append(f.data, make([]byte, ns-size)...)
	}

	m.used += ns - size
}

func (m *model) genFallocate(add func(string)) {
	p := m.pick(files)

	if p == "" {
		return
	}

	_, f, _ := m.lookup(p)
	size := int64(len(f.data))
	off := int64(m.r.Intn(int(size) + 4*m.bs + 1))
	n := int64(1 + m.r.Intn(64*m.bs))
	modes := []int{0, 1, 2, 4, 5}
	mode := modes[m.r.Intn(len(modes))]

	if mode&1 == 0 && m.used+off+n-size > m.maxData {
		return
	}

	if !m.extents {
		mode = 2 // block-mapped files only punch holes
	}

	add(fmt.Sprintf("falloc %s %d %d %d", p, off, n, mode))

	end := off + n

	if mode&2 != 0 || mode&4 != 0 {
		for i := off; i < end && i < size; i++ {
			f.data[i] = 0
		}
	}

	if mode&2 == 0 && mode&1 == 0 && end > size {
		f.data = append(f.data, make([]byte, end-size)...)
		m.used += end - size
	}
}

func (m *model) genXattr(addTry func(string, func(bool))) {
	if !m.xattrs {
		return
	}

	p := m.pick(func(n *mnode) bool { return n.typ == 'f' || n.typ == 'd' })

	if p == "" {
		return
	}

	_, n, _ := m.lookup(p)

	if n.foreign {
		return
	}

	names := []string{"user.a", "user.bb", "user.ccc", "user." + strings.Repeat("n", 200), "trusted.t", "security.s"}
	name := names[m.r.Intn(len(names))]

	if m.r.Intn(4) == 0 {
		addTry(fmt.Sprintf("rmxattr %s %s", p, name), func(ok bool) {
			if ok {
				delete(n.xattrs, name)
			}
		})

		return
	}

	var size int

	switch m.r.Intn(5) {
	case 0:
		size = 0
	case 1, 2:
		size = 1 + m.r.Intn(60)
	case 3:
		size = 100 + m.r.Intn(400)
	default:
		size = 1000 + m.r.Intn(6000)
	}

	seed := m.r.Uint32() & 0xffff

	addTry(fmt.Sprintf("setxattr %s %s %d %d", p, name, size, seed), func(ok bool) {
		if ok {
			v := make([]byte, size)

			for i := range v {
				v[i] = pat(seed, uint64(i))
			}

			n.xattrs[name] = v
		}
	})
}

func (m *model) genAttr(add func(string), addTry func(string, func(bool))) {
	p := m.pick(func(n *mnode) bool { return !n.foreign && n.typ != 'l' && n.typ != 'd' })

	if p == "" {
		return
	}

	_, n, _ := m.lookup(p)
	k := m.r.Intn(4)

	if k == 3 && !m.project {
		k = 1
	}

	switch k {
	case 3: // project ids only move quota usage: no model state
		addTry(fmt.Sprintf("chproj %s %d", p, m.r.Intn(5)), func(bool) {})
	case 0:
		perm := uint32(m.r.Intn(07777 + 1))

		add(fmt.Sprintf("chmod %s %o", p, perm))

		n.perm = perm
	case 1:
		uid, gid := uint32(m.r.Intn(1<<20)), uint32(m.r.Intn(70000))

		add(fmt.Sprintf("chown %s %d %d", p, uid, gid))

		n.uid, n.gid = uid, gid
	default:
		sec, nsec := int64(m.r.Intn(1<<31)), int64(m.r.Intn(1e9))

		add(fmt.Sprintf("utime %s %d %d", p, sec, nsec))

		n.mtime, n.mnsec = sec, nsec

		if !m.nsec {
			n.mnsec = 0
		}
	}
}
