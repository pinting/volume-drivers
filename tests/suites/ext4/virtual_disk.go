// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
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
		Run:  virtualDisk,
		Title: "a virtual disk attached from ext4 on an NVMe disk without a partition table: once the disk is gone, " +
			"the next NVMe disk starts",
	})
}

func virtualDisk(c *harness.Ctx) {
	part := mkfsExt4(c, "e23", "", 512)
	n := c.Attach("e23", part.img, harness.DiskOpts{NVMe: true})
	letter := ""

	for _, v := range waitExt4Volumes(c, n, 1, "E23") {
		letter = v.Letter()
	}

	out := c.RunPS(fmt.Sprintf(`
$vhd = '%s:\disk.vhdx'
$dp = "$env:TEMP\e23.txt"
"create vdisk file=$vhd maximum=100 type=expandable`+"`n"+`select vdisk file=$vhd`+"`n"+`attach vdisk" | Set-Content $dp -Encoding Ascii
diskpart.exe /s $dp; "ATTACH=$LASTEXITCODE"
"select vdisk file=$vhd`+"`n"+`detach vdisk" | Set-Content $dp -Encoding Ascii
diskpart.exe /s $dp; "DETACH=$LASTEXITCODE"
Remove-Item $dp`, letter), 5*time.Minute).Stdout

	c.Expect(strings.Contains(out, "ATTACH=0") && strings.Contains(out, "DETACH=0"), "E23: the virtual disk: %s", report.Tail(out, 2000))
	c.RunPS("Write-VolumeCache "+letter, time.Minute)
	c.Detach("e23")
	c.Must(c.Guest.WaitDriveGone(letter, time.Minute), "E23: after the unplugging")
	fs.NVMeStarts(c)
}
