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

// IsInMemory returns whether the filesystem of path is in the memory of the host or its graphics
// card, and a description of it.
func IsInMemory(path string) (bool, string) {
	const tmpfs, ramfs = 0x01021994, 0x858458f6

	var fs syscall.Statfs_t

	if err := syscall.Statfs(path, &fs); err != nil {
		return false, err.Error()
	}

	free := fmt.Sprintf("%.1f of %.1f GiB free",
		float64(fs.Bavail)*float64(fs.Bsize)/float64(GiB), float64(fs.Blocks)*float64(fs.Bsize)/float64(GiB))

	if fs.Type == tmpfs || fs.Type == ramfs {
		return true, "tmpfs, " + free
	}

	device, err := findDevice(path)

	if err != nil {
		return false, err.Error()
	}

	return strings.HasPrefix(device, "nbd") || strings.HasPrefix(device, "zram"), device + ", " + free
}

// findDevice returns the name of the disk or partition containing path.
func findDevice(path string) (string, error) {
	var stat syscall.Stat_t

	if err := syscall.Stat(path, &stat); err != nil {
		return "", err
	}

	major, minor := (stat.Dev>>8)&0xfff, stat.Dev&0xff|(stat.Dev>>12)&0xfff00
	link, _ := os.Readlink(fmt.Sprintf("/sys/dev/block/%d:%d", major, minor))

	return filepath.Base(link), nil
}
