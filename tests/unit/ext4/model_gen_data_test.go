// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"strings"
)

func (m *model) addWrite(add func(string)) {
	path := m.pickPath(isFile)

	if path == "" {
		return
	}

	_, file, _ := m.lookup(path)
	size := int64(len(file.data))
	offset := m.pickWriteOffset(size)
	length := m.pickWriteLength()

	if m.used+length+offset-size > m.maxData {
		return
	}

	seed := m.random.Uint32() & 0xffffff

	add(fmt.Sprintf("write %s %d %d %d", path, offset, length, seed))
	m.grow(file, offset+length)
	copy(file.data[offset:], createPattern(seed, offset, int(length)))
}

func (m *model) pickWriteOffset(size int64) int64 {
	switch m.random.Intn(6) {
	case 0, 1:
		return size // append
	case 2:
		if size == 0 {
			return 0
		}

		return m.random.Int63n(size) // overwrite
	case 3:
		return size + int64(m.random.Intn(4*m.blockSize)) + 1 // leave a hole
	case 4:
		return int64(m.random.Intn(64)) * int64(m.blockSize) // block aligned
	default:
		return int64(m.random.Intn(1 << 20))
	}
}

func (m *model) pickWriteLength() int64 {
	switch m.random.Intn(8) {
	case 0:
		return int64(m.random.Intn(3 << 20))
	case 1, 2:
		return int64(m.blockSize) * int64(1+m.random.Intn(16))
	default:
		return int64(1 + m.random.Intn(9000))
	}
}

// grow extends a file to at least this size, with zeroes.
func (m *model) grow(file *node, size int64) {
	more := size - int64(len(file.data))

	if more > 0 {
		file.data = append(file.data, make([]byte, more)...)
		m.used += more
	}
}

func (m *model) addTruncate(add func(string)) {
	path := m.pickPath(isFile)

	if path == "" {
		return
	}

	_, file, _ := m.lookup(path)
	size := int64(len(file.data))
	newSize := int64(0)

	switch m.random.Intn(4) {
	case 0:
	case 1:
		if size > 0 {
			newSize = m.random.Int63n(size)
		}
	default:
		newSize = size + int64(m.random.Intn(1<<20))
	}

	if m.used+newSize-size > m.maxData {
		return
	}

	add(fmt.Sprintf("trunc %s %d", path, newSize))
	m.grow(file, newSize)

	file.mtime = 0 // gets set by the truncation

	if newSize < size {
		file.data = file.data[:newSize]
		m.used += newSize - size
	}
}

// flags for e4walk's falloc
const (
	keepSize  = 1
	punchHole = 2
	zeroRange = 4
)

func (m *model) addFallocate(add func(string)) {
	path := m.pickPath(isFile)

	if path == "" {
		return
	}

	_, file, _ := m.lookup(path)
	size := int64(len(file.data))
	offset := int64(m.random.Intn(int(size) + 4*m.blockSize + 1))
	length := int64(1 + m.random.Intn(64*m.blockSize))
	mode := []int{0, keepSize, punchHole, zeroRange, zeroRange | keepSize}[m.random.Intn(5)]

	if mode&keepSize == 0 && m.used+offset+length-size > m.maxData {
		return
	}

	if !m.extents {
		mode = punchHole // the only one supported for block-mapped files
	}

	add(fmt.Sprintf("falloc %s %d %d %d", path, offset, length, mode))

	if mode&(punchHole|zeroRange) != 0 {
		clear(file.data[min(offset, size):min(offset+length, size)])
	}

	if mode&(punchHole|keepSize) == 0 {
		m.grow(file, offset+length)
	}
}

func (m *model) addXattr(addTry func(string, func(bool))) {
	if !m.xattrs {
		return
	}

	p := m.pickPath(func(n *node) bool { return n.typ == 'f' || n.typ == 'd' })

	if p == "" {
		return
	}

	_, n, _ := m.lookup(p)

	if n.foreign {
		return
	}

	names := []string{"user.a", "user.bb", "user.ccc", "user." + strings.Repeat("n", 200), "trusted.t", "security.s"}
	name := names[m.random.Intn(len(names))]

	if m.random.Intn(4) == 0 {
		addTry(fmt.Sprintf("rmxattr %s %s", p, name), func(ok bool) {
			if ok {
				delete(n.xattrs, name)
			}
		})

		return
	}

	if to := names[m.random.Intn(3)]; strings.HasPrefix(name, "user.") && m.random.Intn(4) == 0 {
		addTry(fmt.Sprintf("mvxattr %s %s %s", p, name, to), func(ok bool) {
			if ok && to != name {
				n.xattrs[to] = n.xattrs[name]

				delete(n.xattrs, name)
			}
		})

		return
	}

	var size int

	switch m.random.Intn(5) {
	case 0:
		size = 0
	case 1, 2:
		size = 1 + m.random.Intn(60)
	case 3:
		size = 100 + m.random.Intn(400)
	default:
		size = 1000 + m.random.Intn(6000)
	}

	seed := m.random.Uint32() & 0xffff

	addTry(fmt.Sprintf("setxattr %s %s %d %d", p, name, size, seed), func(ok bool) {
		if ok {
			n.xattrs[name] = createPattern(seed, 0, size)
		}
	})
}

func (m *model) addAttributes(add func(string), addTry func(string, func(bool))) {
	path := m.pickPath(func(n *node) bool { return !n.foreign && n.typ != 'l' && n.typ != 'd' })

	if path == "" {
		return
	}

	_, n, _ := m.lookup(path)
	kind := m.random.Intn(4)

	if kind == 3 && !m.project {
		kind = 1
	}

	switch kind {
	case 0:
		n.perm = uint32(m.random.Intn(0o7777 + 1))

		add(fmt.Sprintf("chmod %s %o", path, n.perm))
	case 1:
		n.uid, n.gid = uint32(m.random.Intn(1<<20)), uint32(m.random.Intn(70000))

		add(fmt.Sprintf("chown %s %d %d", path, n.uid, n.gid))
	case 2:
		n.mtime, n.mtimeNsec = int64(m.random.Intn(1<<31)), int64(m.random.Intn(1e9))

		add(fmt.Sprintf("utime %s %d %d", path, n.mtime, n.mtimeNsec))

		if !m.nsec {
			n.mtimeNsec = 0
		}
	default: // project IDs only affect quota usage, which isn't in the model
		addTry(fmt.Sprintf("chproj %s %d", path, m.random.Intn(5)), func(bool) {})
	}
}
