package btrfs

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"strings"
)

// Node is a file, a directory, ... of a subvolume: as Linux's tools find it on the disk, or as a send stream makes it.
type Node struct {
	Type     byte // 'f', 'd', 'l' (symlink), 'c', 'b', 'p' (FIFO), 's' (socket)
	Mode     uint32
	UID, GID uint64
	Major    uint64
	Minor    uint64
	Mtime    string // seconds.nanoseconds; in a stream, "" until it's sent after the last change
	Size     int64
	Hash     string // of a file's content
	Target   string
	Xattrs   map[string]string
	Entries  map[string]*Node

	data []byte
}

// Subvolume is one with everything in it.
type Subvolume struct {
	Name     string
	UUID     string // hex; the received one, if it has been received
	CTransID uint64
	Root     *Node
}

func (s *Subvolume) key() string {
	return fmt.Sprintf("%s/%d", s.UUID, s.CTransID)
}

// copy returns a snapshot. Files with several names stay one file.
func (s *Subvolume) copy() *Subvolume {
	seen := map[*Node]*Node{}
	var dup func(n *Node) *Node
	dup = func(n *Node) *Node {
		if seen[n] == nil {
			c := *n
			seen[n] = &c
			c.data, c.Xattrs = bytes.Clone(n.data), maps.Clone(n.Xattrs)

			if n.Entries != nil {
				c.Entries = map[string]*Node{}

				for name, e := range n.Entries {
					c.Entries[name] = dup(e)
				}
			}
		}

		return seen[n]
	}

	return &Subvolume{Root: dup(s.Root)}
}

// Compare says how got differs from want: names, which names are the same file, contents and metadata.
func (want *Subvolume) Compare(got *Subvolume) (problems []string) {
	say := func(path, problem string) { problems = append(problems, "/"+path+": "+problem) }
	pair, back := map[*Node]*Node{}, map[*Node]*Node{}
	var walk func(path string, w, g *Node)
	walk = func(path string, w, g *Node) {
		if pair[w] != nil || back[g] != nil {
			if pair[w] != g {
				say(path, "other names of the file are linked to it")
			}

			return
		}

		pair[w], back[g] = g, w

		if w.Type != g.Type {
			say(path, fmt.Sprintf("type %c, should be %c", g.Type, w.Type))

			return
		}

		for _, d := range w.differences(g) {
			say(path, d)
		}

		for n, e := range w.Entries {
			if g.Entries[n] == nil {
				say(path, fmt.Sprintf("no %q", n))
			} else {
				walk(strings.TrimPrefix(path+"/"+n, "/"), e, g.Entries[n])
			}
		}

		for n := range g.Entries {
			if w.Entries[n] == nil {
				say(path, fmt.Sprintf("unexpected: %q", n))
			}
		}
	}

	walk("", want.Root, got.Root)

	return problems
}

// differences says how g differs from w, which is of the same type, but for what's below them.
func (w *Node) differences(g *Node) (out []string) {
	say := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }

	if w.Size != g.Size {
		say("%d bytes, should be %d", g.Size, w.Size)
	} else if w.Hash != g.Hash {
		say("the content differs")
	}

	if w.Target != g.Target {
		say("leads to %q, should to %q", g.Target, w.Target)
	}

	if w.Major != g.Major || w.Minor != g.Minor {
		say("device %d:%d, should be %d:%d", g.Major, g.Minor, w.Major, w.Minor)
	}

	if w.Mode != g.Mode && w.Type != 'l' { // (a symlink's can't be set)
		say("mode %o, should be %o", g.Mode, w.Mode)
	}

	if w.UID != g.UID || w.GID != g.GID {
		say("owner %d:%d, should be %d:%d", g.UID, g.GID, w.UID, w.GID)
	}

	if w.Mtime != g.Mtime {
		say("mtime %q, should be %q", g.Mtime, w.Mtime)
	}

	for n, v := range w.Xattrs {
		if x, ok := g.Xattrs[n]; !ok {
			say("no xattr %q", n)
		} else if x != v {
			say("xattr %q is %q, should be %q", n, x, v)
		}
	}

	for n := range g.Xattrs {
		if _, ok := w.Xattrs[n]; !ok {
			say("unexpected xattr %q", n)
		}
	}

	return out
}

// find returns what's at a path, which may not lead through a symlink.
func (s *Subvolume) find(path string) (*Node, error) {
	n := s.Root

	if path == "" {
		return n, nil
	}

	for _, name := range strings.Split(path, "/") {
		if n = n.Entries[name]; n == nil {
			return nil, fmt.Errorf("%q doesn't exist (no %q)", path, name)
		}
	}

	return n, nil
}

func (s *Subvolume) parent(path string) (*Node, string, error) {
	dir, name := "", path

	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		dir, name = path[:i], path[i+1:]
	}

	if name == "" || name == "." || name == ".." || len(name) > 255 || strings.ContainsRune(name, 0) {
		return nil, "", fmt.Errorf("%q isn't a name", path)
	}

	d, err := s.find(dir)

	if err == nil && d.Type != 'd' {
		err = fmt.Errorf("%q isn't a directory", dir)
	}

	return d, name, err
}

func (s *Subvolume) add(path string, n *Node) error {
	d, name, err := s.parent(path)

	if err != nil {
		return err
	}

	if d.Entries[name] != nil {
		return fmt.Errorf("%q exists", path)
	}

	d.Entries[name], d.Mtime = n, ""

	return nil
}

func (s *Subvolume) remove(path string, dir bool) error {
	d, name, err := s.parent(path)

	if err != nil {
		return err
	}

	n := d.Entries[name]

	if n == nil || (n.Type == 'd') != dir || len(n.Entries) > 0 {
		return fmt.Errorf("%q doesn't exist, is of the wrong type or isn't empty", path)
	}

	delete(d.Entries, name)

	d.Mtime = ""

	return nil
}

func (n *Node) contains(x *Node) bool {
	if n == x {
		return true
	}

	for _, e := range n.Entries {
		if e.contains(x) {
			return true
		}
	}

	return false
}

// rename gives what's at a path another one, where nothing may be yet.
func (s *Subvolume) rename(from, to string) error {
	n, err := s.find(from)

	if err != nil {
		return err
	}

	d, _, err := s.parent(to)

	if err != nil {
		return err
	}

	if n.contains(d) {
		return errors.New("into itself")
	}

	if err := s.add(to, n); err != nil {
		return err
	}

	d, name, err := s.parent(from)

	if err == nil {
		delete(d.Entries, name)

		d.Mtime = ""
	}

	return err
}

// maxFile is the size a file may have here: its contents are in memory.
const maxFile = 1 << 30

// resize cuts a file off, or puts zeros after its end.
func (n *Node) resize(size uint64) error {
	if size > maxFile {
		return fmt.Errorf("to %d bytes", size)
	}

	if old := uint64(len(n.data)); size < old {
		n.data = n.data[:size:size]
	} else {
		n.data = append(n.data, make([]byte, size-old)...)
	}

	n.Mtime = ""

	return nil
}

// write puts data into a file.
func (n *Node) write(off uint64, data []byte) error {
	if off > maxFile {
		return fmt.Errorf("data at %d", off)
	}

	if err := n.resize(max(off+uint64(len(data)), uint64(len(n.data)))); err != nil {
		return err
	}

	copy(n.data[off:], data)

	return nil
}
