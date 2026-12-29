// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"strconv"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:    "B6",
		Name:  "btrfs-full",
		Run:   testFull,
		Title: "the volume is filled up and emptied, several times: no wedge at \"disk full\", deleting works, and it stays consistent",
	})
}

// emptyFullScript creates small files on a full volume, with their data stored inline in the
// metadata, and then deletes everything except for kept.bin.
const emptyFullScript = `
$n = 0
New-Item -ItemType Directory -Force '{{l}}:\small' | Out-Null
try { for (; $n -lt 3000; $n++) { [IO.File]::WriteAllText("{{l}}:\small\$n.txt", 'x' * 900) } } catch { }
"SMALL=$n"
Remove-Item '{{l}}:\fill.bin' -ErrorAction Stop
Remove-Item -Recurse -Force '{{l}}:\small' -ErrorAction Stop
{{flush}}
Start-Sleep 5
"FREE=" + (Get-PSDrive {{l}}).Free`

func testFull(c *harness.Ctx) {
	tree := c.PushTree()
	v := c.NewVolume(harness.VolumeSpec{
		ID:        "b6",
		Size:      500 * mib,
		HostFiles: image.Files{"kept.bin": pattern.Bytes(c.Seed, 7200, 2*mib)},
	})

	kept := c.HashFile(v.Path("kept.bin"))
	first := 0

	for round := 1; round <= 4; round++ {
		written, _ := strconv.Atoi(findField(runTool(c, "fill", v.Path("fill.bin")), `FILL bytes=(\d+)`))
		out := c.MustRunPS(renderPS(emptyFullScript, v.Letter), 20*time.Minute)

		c.Logf("B6 round %d: %d MiB written, then %s", round, written>>20, joinLines(out))

		if round == 1 {
			first = written

			c.Expect(first > 200*mib, "B6: full after %d MiB of 500", first>>20)
		}

		c.Expect(written > first*8/10,
			"B6 round %d: full after %d MiB, %d MiB the first time", round, written>>20, first>>20)

		c.Expect(c.HashFile(v.Path("kept.bin")) == kept, "B6: another file changed")
	}

	c.CopyTree(v.Letter, "tree")
	verifyVolume(c, v, image.MergeTrees(tree.AddPrefix("tree"), image.Tree{"kept.bin": kept}), "B6")
}
