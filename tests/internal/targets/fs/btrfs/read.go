// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
)

var (
	inodeRE   = regexp.MustCompile(`^\t\tblock group \d+ mode (\d+) links \d+ uid (\d+) gid (\d+) rdev (\d+)`)
	sizeRE    = regexp.MustCompile(`^\t\tgeneration \d+ transid \d+ size (\d+) `)
	mtimeRE   = regexp.MustCompile(`^\t\tmtime (\d+\.\d+) `)
	refRE     = regexp.MustCompile(`^\t\tindex \d+ namelen \d+ name: (.*)$`)
	backrefRE = regexp.MustCompile(`^\t\troot backref key dirid \d+ sequence \d+ name (.*)$`)
)

var nodeTypes = map[uint64]byte{0o10: 'f', 0o4: 'd', 0o12: 'l', 0o2: 'c', 0o6: 'b', 0o1: 'p', 0o14: 's'}

// rootInfo contains what the root tree says about a subvolume.
type rootInfo struct {
	name     string
	uuid     string
	received string
	ctransid string
	rtransid string
}

// Restore extracts all files of all subvolumes to a new directory in work, which the caller has to
// delete.
func Restore(img, work string) (string, error) {
	out, err := os.MkdirTemp(work, "btrfsx-")

	if err != nil {
		return "", err
	}

	if _, err := hostexec.Must(nil, "btrfs", "restore", "-S", "-s", img, out); err != nil {
		os.RemoveAll(out)

		return "", err
	}

	return out, nil
}

// ReadSubvolumes reads the subvolumes of an image. Names, links and metadata are from the dump of
// the trees by btrfs-progs, and the contents of the files from what Restore has extracted.
func ReadSubvolumes(img, restored string, names ...string) (map[string]*Subvolume, error) {
	roots, err := readRoots(img)

	if err != nil {
		return nil, err
	}

	subvolumes := map[string]*Subvolume{}

	for id, info := range roots {
		if !slices.Contains(names, info.name) {
			continue
		}

		subvolume, err := readSubvolume(img, id, restored, info)

		if err != nil {
			return nil, fmt.Errorf("subvolume %s: %w", info.name, err)
		}

		subvolumes[info.name] = subvolume
	}

	for _, name := range names {
		if subvolumes[name] == nil {
			return nil, fmt.Errorf("there's no subvolume %s", name)
		}
	}

	return subvolumes, nil
}

// readRoots reads the root tree, and returns the subvolumes by the ID of their tree.
func readRoots(img string) (map[string]*rootInfo, error) {
	items, err := dumpItems("1", img)

	if err != nil {
		return nil, err
	}

	roots := map[string]*rootInfo{}

	for _, item := range items {
		if item.kind != "ROOT_ITEM" && item.kind != "ROOT_BACKREF" {
			continue
		}

		if roots[item.object] == nil {
			roots[item.object] = &rootInfo{}
		}

		for _, line := range item.lines {
			roots[item.object].parse(line)
		}
	}

	return roots, nil
}

func (r *rootInfo) parse(line string) {
	if found := backrefRE.FindStringSubmatch(line); found != nil {
		r.name = unescape(found[1])

		return
	}

	fields := strings.Fields(line)

	switch {
	case len(fields) == 2 && fields[0] == "uuid":
		r.uuid = fields[1]
	case len(fields) == 2 && fields[0] == "received_uuid":
		r.received = fields[1]
	case len(fields) == 8 && fields[0] == "ctransid":
		r.ctransid = fields[1]
		r.rtransid = fields[7]
	}
}

func readSubvolume(img, id, restored string, info *rootInfo) (*Subvolume, error) {
	uuid := info.uuid

	if info.rtransid != "0" {
		uuid = info.received
	}

	ctransid, err := strconv.ParseUint(info.ctransid, 10, 64)

	if err != nil {
		return nil, err
	}

	root, err := readTree(img, id)

	if err != nil {
		return nil, err
	}

	if err := root.readContents(filepath.Join(restored, info.name)); err != nil {
		return nil, err
	}

	return &Subvolume{
		Name:     info.name,
		UUID:     strings.ReplaceAll(uuid, "-", ""),
		CTransID: ctransid,
		Root:     root,
	}, nil
}

// readTree reads the tree of a subvolume and returns its root directory.
func readTree(img, id string) (*Node, error) {
	items, err := dumpItems(id, img)

	if err != nil {
		return nil, err
	}

	nodes := map[string]*Node{}

	for _, item := range items {
		if err := addItem(nodes, item); err != nil {
			return nil, fmt.Errorf("inode %s of tree %s: %w", item.object, id, err)
		}
	}

	for _, item := range items {
		if item.kind != "INODE_REF" || item.object == item.offset { // the root directory is its own parent
			continue
		}

		if err := addNames(nodes, item); err != nil {
			return nil, fmt.Errorf("inode %s of tree %s: %w", item.object, id, err)
		}
	}

	if nodes["256"] == nil {
		return nil, fmt.Errorf("tree %s has no root directory", id)
	}

	return nodes["256"], nil
}

// addItem processes an item that describes an inode itself.
func addItem(nodes map[string]*Node, item treeItem) error {
	switch item.kind {
	case "INODE_ITEM":
		node, err := parseInode(item)
		nodes[item.object] = node

		return err
	case "INODE_EXTREF":
		return errors.New("more links than this reads")
	case "XATTR_ITEM":
		return nodes[item.object].parseXattrs(item)
	default:
		return nil
	}
}

// addNames adds an inode to the directory given by an INODE_REF.
func addNames(nodes map[string]*Node, item treeItem) error {
	dir := nodes[item.offset]

	if dir == nil || dir.Entries == nil {
		return fmt.Errorf("it is in %s, which isn't a directory", item.offset)
	}

	for _, line := range item.lines {
		if found := refRE.FindStringSubmatch(line); found != nil {
			dir.Entries[unescape(found[1])] = nodes[item.object]
		}
	}

	return nil
}

// parseInode returns the node for an INODE_ITEM.
func parseInode(item treeItem) (*Node, error) {
	node := &Node{Xattrs: map[string]string{}}

	for _, line := range item.lines {
		if found := mtimeRE.FindStringSubmatch(line); found != nil {
			node.Mtime = found[1]
		}

		if found := sizeRE.FindStringSubmatch(line); found != nil {
			size, err := strconv.ParseInt(found[1], 10, 64)

			if err != nil {
				return nil, err
			}

			node.Size = size
		}

		if found := inodeRE.FindStringSubmatch(line); found != nil {
			if err := node.parseMode(found[1:]); err != nil {
				return nil, err
			}
		}
	}

	if node.Type == 0 {
		return nil, errors.New("no mode, or an unknown one")
	}

	if node.Type == 'd' {
		node.Entries = map[string]*Node{}
	}

	return node, nil
}

func (n *Node) parseMode(fields []string) error {
	var mode, device uint64

	if _, err := fmt.Sscanf(strings.Join(fields, " "), "%o %d %d %d", &mode, &n.UID, &n.GID, &device); err != nil {
		return err
	}

	n.Type = nodeTypes[mode>>12]
	n.Mode = uint32(mode & 0o7777)

	if n.Type == 'c' || n.Type == 'b' {
		n.Major = device >> 20
		n.Minor = device & 0xFFFFF
	}

	return nil
}

func (n *Node) parseXattrs(item treeItem) error {
	if n == nil {
		return errors.New("an xattr, but no inode")
	}

	name := ""

	for _, line := range item.lines {
		if text, ok := strings.CutPrefix(line, "\t\tname: "); ok {
			name = unescape(text)
			n.Xattrs[name] = ""
		}

		if text, ok := strings.CutPrefix(line, "\t\tdata "); ok {
			n.Xattrs[name] = unescape(text)
		}
	}

	return nil
}

// readContents fills in the contents of a node and everything below it, using what was extracted to
// path.
func (n *Node) readContents(path string) error {
	var err error

	switch n.Type {
	case 'f':
		n.Hash, err = image.HashFile(path)
	case 'l':
		n.Target, err = os.Readlink(path)
	default:
		n.Size = 0 // for a directory this depends on the names in it, and is up to the receiver
	}

	if err != nil {
		return err
	}

	for name, entry := range n.Entries {
		if err := entry.readContents(filepath.Join(path, name)); err != nil {
			return err
		}
	}

	return nil
}
