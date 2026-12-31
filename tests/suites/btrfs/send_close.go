// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:   "B62",
		Name: "btrfs-send-close",
		Run:  testSendClose,
		Title: "files are written and deleted and the volume is committed all the time while a snapshot is sent again and again: " +
			"nothing hangs",
	})
}

func testSendClose(c *harness.Ctx) {
	const seconds = 90

	data := make([]byte, 64<<20)
	fill := rand.NewChaCha8([32]byte{62})
	_, _ = fill.Read(data)

	c.FS = btrfsfs.New("--subvol", "rw:work")
	v := c.NewVolume(harness.VolumeSpec{ID: "b62", Size: 1 << 30, HostFiles: image.Files{"work/file": data}})

	runTool(c, "snapshot", fmt.Sprintf(`%s %s:\ s1 ro`, v.Path("work"), v.Letter))
	c.MustRunPS(fmt.Sprintf(`[void](mkdir %s:\churn)`, v.Letter), time.Minute)

	// A program that hangs in the driver can't be ended, so read what it says from a file.
	out := c.MustRunPS(fmt.Sprintf(`$log = "$env:TEMP\sendclose.txt"
Start-Process -NoNewWindow '%s' 'sendclose %s %s %d' -RedirectStandardOutput $log -RedirectStandardError "$log.err"
for ($i = 0; $i -lt %d; $i++) {
    Start-Sleep 1
    $text = [string](Get-Content $log, "$log.err" -ErrorAction SilentlyContinue)
    if ($text -match 'FAIL|SENDCLOSE_OK|failed|error') { break }
}
$text`, c.Tool("btrtest.exe"), v.Path("churn"), v.Path("s1"), seconds, seconds+120), 10*time.Minute)

	c.Expect(strings.Contains(out, "SENDCLOSE_OK"), "B62: %s", report.Tail(out, 2000))
	c.Logf("B62: %s", strings.TrimSpace(out))
	checkClean(c, v.Letter, "after the sends")
	v.Done()
}
