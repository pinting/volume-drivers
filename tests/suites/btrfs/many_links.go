// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:   "B15",
		Name: "btrfs-many-links",
		Run:  testManyLinks,
		Title: "a file with so many hard links in one folder that their names don't fit into one item: made and deleted in one " +
			"commit with other files, and nothing of those is lost",
	})
}

const manyLinks = 220

var longLinkName = strings.Repeat("a long name ", 9)

// all of this is done in a single commit, so the files created afterwards have higher inode numbers
// than the one with the links
const makeLinksScript = `
$ErrorActionPreference = 'Stop'
Add-Type -Namespace W -Name K -MemberDefinition @'
[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
public static extern bool CreateHardLink(string n, string e, IntPtr s);
'@
for ($i = 0; $i -lt {{n}}; $i++) {
    if (-not [W.K]::CreateHardLink("{{l}}:\links\{{name}}$i.txt", '{{l}}:\links\many.txt', 0)) { throw "link $i" }
}
mkdir {{l}}:\after | Out-Null
foreach ($i in 0..99) { [IO.File]::WriteAllText("{{l}}:\after\f$i.txt", "file $i") }`

// deleteLinksScript deletes most of the links again in a random order, while creating other files
// in the same commit.
const deleteLinksScript = `
$ErrorActionPreference = 'Stop'
for ($i = 0; $i -lt {{n}}; $i++) {
    $k = ($i * 37) % {{n}}
    if ($k % 11) { [IO.File]::Delete("{{l}}:\links\{{name}}$k.txt") }
}
foreach ($i in 0..49) { [IO.File]::WriteAllText("{{l}}:\after\late$i.txt", "late $i") }`

func testManyLinks(c *harness.Ctx) {
	files := image.Files{"links/many.txt": []byte("one file")}
	v := c.NewVolume(harness.VolumeSpec{ID: "b15", Size: 400 * mib, HostFiles: files})

	c.Flush(v.Letter)
	c.MustRunPS(renderPS(makeLinksScript, v.Letter, "n", manyLinks, "name", longLinkName), 5*time.Minute)

	for i := range manyLinks {
		files[fmt.Sprintf("links/%s%d.txt", longLinkName, i)] = []byte("one file")
	}

	for i := range 100 {
		files[fmt.Sprintf("after/f%d.txt", i)] = fmt.Appendf(nil, "file %d", i)
	}

	v.Remount()
	checkTree(c, v, files.Hash(), "B15, all links made")
	c.MustRunPS(renderPS(deleteLinksScript, v.Letter, "n", manyLinks, "name", longLinkName), 5*time.Minute)

	for i := range manyLinks {
		if i%11 != 0 {
			delete(files, fmt.Sprintf("links/%s%d.txt", longLinkName, i))
		}
	}

	for i := range 50 {
		files[fmt.Sprintf("after/late%d.txt", i)] = fmt.Appendf(nil, "late %d", i)
	}

	v.Remount()
	checkTree(c, v, files.Hash(), "B15, most of them deleted")
	v.Eject()
	v.LastVerify(files.Hash())
}
