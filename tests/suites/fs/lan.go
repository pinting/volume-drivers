// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F34",
		Name: "lan",
		Run:  sharedFolder,
		Title: "a folder shared in the network (SMB), used through the share and locally at the same time: either side reads what the " +
			"other wrote, new files are announced, robocopy and a SQLite database work through it, and oplocks make others wait",
	})
}

func sharedFolder(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f34", Size: 1024 * MiB, NVMe: fsxOnNVMe(c)})
	const share = `\\localhost\wllan`
	dir := v.Path("shared")

	c.MustRunPS(harness.RenderPS(`
$ErrorActionPreference = 'Stop'
Remove-SmbShare -Name wllan -Force -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force '{{dir}}' | Out-Null
New-SmbShare -Name wllan -Path '{{dir}}' -FullAccess Everyone | Out-Null
`, map[string]string{"dir": dir}), 5*time.Minute)

	unshare := func() { c.RunPS("Remove-SmbShare -Name wllan -Force -ErrorAction SilentlyContinue", 2*time.Minute) }

	c.Defer(unshare)

	run := func(what, ok, cmd string) {
		out := strings.TrimSpace(c.RunPS(cmd+" 2>&1 | Out-String", 10*time.Minute).Stdout)

		c.Expect(strings.Contains(out, ok), "F34, %s: %s", what, out)
		c.Logf("F34, %s: %s", what, out)
	}

	lan := c.Tool("lan.exe")

	run("oplocks", "OPLOCKS_OK", fmt.Sprintf("%s oplocks %s", lan, v.Path("oplock.txt")))
	run("notifications", "NOTIFY_OK", fmt.Sprintf("%s notify %s %s", lan, dir, share))

	for round := uint64(0); round < 3; round++ {
		run("both sides", "LAN_OK", fmt.Sprintf("%s coherent %s %s %d 40", lan, dir, share, c.Seed+round))
	}

	run("SQLite", "SQLITE_OK", fmt.Sprintf(`%s sqlite %s\delete.db 3 15 delete`, c.Tool("shared.exe"), share))
	run("robocopy", "COPY_OK", harness.RenderPS(`
& {
  robocopy C:\Windows\System32\drivers {{share}}\tree /E /R:0 /W:0 /XF *.sys_ /NFL /NDL /NJH /NP | Out-Null
  robocopy {{share}}\tree {{share}}\tree2 /E /R:0 /W:0 /MT:8 /NFL /NDL /NJH /NP | Out-Null
  $a = Get-ChildItem -Recurse -File '{{dir}}\tree'
  $bad = @($a | Where-Object { (Get-FileHash $_.FullName).Hash -ne (Get-FileHash $_.FullName.Replace('\tree\', '\tree2\')).Hash })
  if ($a.Count -gt 50 -and !$bad) { "COPY_OK $($a.Count) files" } else { "$($a.Count) files; different: $bad" }
}`, map[string]string{"dir": dir, "share": share}))

	unshare()
	settled(c, v)
}
