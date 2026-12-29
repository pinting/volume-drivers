// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"strings"
)

// Subvolume is a subvolume with all of its contents.
type Subvolume struct {
	Name     string
	UUID     string // in hex; if the subvolume was received this is the received UUID
	CTransID uint64
	Root     *Node
}

// Find returns the node at a path, or nil if there isn't one.
func (s *Subvolume) Find(path string) *Node {
	node, err := s.find(path)

	if err != nil {
		return nil
	}

	return node
}

func (s *Subvolume) getKey() string {
	return fmt.Sprintf("%s/%d", s.UUID, s.CTransID)
}

// snapshot returns a copy, in which hard links are still the same file.
func (s *Subvolume) snapshot() *Subvolume {
	return &Subvolume{Root: copyNode(s.Root, map[*Node]*Node{})}
}

func copyNode(node *Node, copies map[*Node]*Node) *Node {
	if copies[node] != nil {
		return copies[node]
	}

	copied := *node
	copies[node] = &copied
	copied.data = bytes.Clone(node.data)
	copied.Xattrs = maps.Clone(node.Xattrs)
	copied.Entries = maps.Clone(node.Entries)

	for name, entry := range copied.Entries {
		copied.Entries[name] = copyNode(entry, copies)
	}

	return &copied
}

// find returns the node at a path, which mustn't go through a symlink.
func (s *Subvolume) find(path string) (*Node, error) {
	node := s.Root

	if path == "" {
		return node, nil
	}

	for _, name := range strings.Split(path, "/") {
		node = node.Entries[name]

		if node == nil {
			return nil, fmt.Errorf("%q doesn't exist (no %q)", path, name)
		}
	}

	return node, nil
}

// findParent returns the directory containing a path, and the last part of the path.
func (s *Subvolume) findParent(path string) (*Node, string, error) {
	dir, name := "", path

	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		dir, name = path[:i], path[i+1:]
	}

	if name == "" || name == "." || name == ".." || len(name) > 255 || strings.ContainsRune(name, 0) {
		return nil, "", fmt.Errorf("%q isn't a name", path)
	}

	parent, err := s.find(dir)

	if err != nil {
		return nil, "", err
	}

	if parent.Type != 'd' {
		return nil, "", fmt.Errorf("%q isn't a directory", dir)
	}

	return parent, name, nil
}

func (s *Subvolume) add(path string, node *Node) error {
	parent, name, err := s.findParent(path)

	if err != nil {
		return err
	}

	if parent.Entries[name] != nil {
		return fmt.Errorf("%q exists", path)
	}

	parent.Entries[name] = node
	parent.Mtime = ""

	return nil
}

func (s *Subvolume) remove(path string, dir bool) error {
	parent, name, err := s.findParent(path)

	if err != nil {
		return err
	}

	node := parent.Entries[name]

	if node == nil || (node.Type == 'd') != dir || len(node.Entries) > 0 {
		return fmt.Errorf("%q doesn't exist, is of the wrong type or isn't empty", path)
	}

	delete(parent.Entries, name)

	parent.Mtime = ""

	return nil
}

// rename renames a node. There must be nothing at the new path yet.
func (s *Subvolume) rename(from, to string) error {
	node, err := s.find(from)

	if err != nil {
		return err
	}

	target, _, err := s.findParent(to)

	if err != nil {
		return err
	}

	if node.contains(target) {
		return errors.New("into itself")
	}

	if err := s.add(to, node); err != nil {
		return err
	}

	parent, name, err := s.findParent(from)

	if err != nil {
		return err
	}

	delete(parent.Entries, name)

	parent.Mtime = ""

	return nil
}
