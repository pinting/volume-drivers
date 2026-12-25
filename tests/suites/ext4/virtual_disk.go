// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/suites/fs"
)

func init() {
	register(harness.Test{
		ID:   "E23",
		Name: "virtual-disk-no-partitions",
		Run:  testVirtualDisk,
		Title: "a virtual disk attached from ext4 on an NVMe disk without a partition table: once the disk is gone, " +
			"the next NVMe disk starts",
	})
}

const virtualDiskScript = `
$vhd = '{{l}}:\disk.vhdx'
$commands = "$env:TEMP\e23.txt"
"create vdisk file=$vhd maximum=100 type=expandable", "select vdisk file=$vhd", 'attach vdisk' | Set-Content $commands -Encoding Ascii
diskpart.exe /s $commands
"ATTACH=$LASTEXITCODE"
"select vdisk file=$vhd", 'detach vdisk' | Set-Content $commands -Encoding Ascii
diskpart.exe /s $commands
"DETACH=$LASTEXITCODE"
Remove-Item $commands`

func testVirtualDisk(c *harness.Ctx) {
	part := makePartition(c, "e23", "", 512)
	disk := c.Attach("e23", part.image, harness.DiskOpts{NVMe: true})
	letter := waitVolumes(c, disk, 1, "E23")[0].Letter() // (partition 0: the whole disk)
	out := c.RunPS(harness.RenderPS(virtualDiskScript, map[string]string{"l": letter}), 5*time.Minute).Stdout

	c.Expect(strings.Contains(out, "ATTACH=0") && strings.Contains(out, "DETACH=0"),
		"E23: the virtual disk: %s", report.Tail(out, 2000))

	c.RunPS("Write-VolumeCache "+letter, time.Minute)
	c.Detach("e23")
	c.Must(c.Guest.WaitDriveGone(letter, time.Minute), "E23: after the unplugging")
	fs.CheckNVMeStarts(c)
}
