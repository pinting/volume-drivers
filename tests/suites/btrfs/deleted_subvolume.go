// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:      "B19",
		Name:    "btrfs-deleted-subvolume",
		OnlyEnc: "none",
		Run:     testDeletedSubvolume,
		Title: "subvolumes deleted while their files are open and mapped, just made and long on the disk: what is done through the old " +
			"handles harms nothing, a send, a snapshot or \"received\" is refused, and all of the space comes back",
	})
}

func testDeletedSubvolume(c *harness.Ctx) {
	c.FS = btrfsfs.New("--subvol", "ro:keep")
	files := image.Files{"keep/file.txt": []byte("in a subvolume that stays"), "file.txt": []byte("beside it")}
	v := c.NewVolume(harness.VolumeSpec{ID: "b19", Size: 400 * mib, HostFiles: files})

	c.Logf("B19: %s", strings.TrimSpace(runTool(c, "delsubvol", v.Letter+" 4")))
	v.Eject()
	v.LastVerify(files.Hash())
}
