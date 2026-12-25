// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package image

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// InMemory says whether the file system of path is in the host's memory, or in its graphics card's, and what it is.
func InMemory(path string) (bool, string) {
	var st syscall.Statfs_t

	if err := syscall.Statfs(path, &st); err != nil {
		return false, err.Error()
	}

	free := fmt.Sprintf("%.1f of %.1f GiB free", float64(st.Bavail)*float64(st.Bsize)/(1<<30), float64(st.Blocks)*float64(st.Bsize)/(1<<30))
	const tmpfs, ramfs = 0x01021994, 0x858458f6

	if st.Type == tmpfs || st.Type == ramfs {
		return true, "tmpfs, " + free
	}

	var s syscall.Stat_t

	if err := syscall.Stat(path, &s); err != nil {
		return false, err.Error()
	}

	major, minor := (s.Dev>>8)&0xfff, s.Dev&0xff|(s.Dev>>12)&0xfff00
	dev, _ := os.Readlink(fmt.Sprintf("/sys/dev/block/%d:%d", major, minor))
	name := filepath.Base(dev)

	return strings.HasPrefix(name, "nbd") || strings.HasPrefix(name, "zram"), name + ", " + free
}
