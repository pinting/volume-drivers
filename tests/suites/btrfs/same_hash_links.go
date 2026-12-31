// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:   "B64",
		Name: "btrfs-same-hash-links",
		Run:  testSameHashLinks,
		Title: "two hard links of a file whose names have the same hash, made when it had many others: after all others and one of " +
			"the two have been deleted, the file system still knows about the remaining one",
	})
}

// The CRC-32C of these is the same, whichever folder they are in. They are longer than the other
// names, so that they don't fit into what these leave of the item for the first ones.
var (
	firstSameHash  = longLinkName + "link wnrarklrh"
	secondSameHash = longLinkName + "link uhfannpto"
)

const hardLinkType = `
$ErrorActionPreference = 'Stop'
Add-Type -Namespace W -Name K -MemberDefinition @'
[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
public static extern bool CreateHardLink(string n, string e, IntPtr s);
'@
`

const makeOthersScript = hardLinkType + `
foreach ($i in 0..{{n}}) {
    if (-not [W.K]::CreateHardLink("{{l}}:\links\{{name}}$i.txt", '{{l}}:\links\many.txt', 0)) { throw "link $i" }
}`

const makeSameHashScript = hardLinkType + `
foreach ($name in '{{first}}', '{{second}}') {
    if (-not [W.K]::CreateHardLink("{{l}}:\links\$name", '{{l}}:\links\many.txt', 0)) { throw "link $name" }
}`

const deleteOthersScript = `
$ErrorActionPreference = 'Stop'
foreach ($i in 0..{{n}}) { [IO.File]::Delete("{{l}}:\links\{{name}}$i.txt") }
[IO.File]::Delete('{{l}}:\links\many.txt')`

// testSameHashLinks checks what WinBtrfs does with links that no longer fit into the item for the
// first ones. Each of these has an item of its own, unless the hash is the same. When one of two in
// the same item was deleted, it used to be looked for twice, and the second time the other one was
// deleted instead. Its name was still in the folder, but the file didn't know about it.
func testSameHashLinks(c *harness.Ctx) {
	files := image.Files{"links/many.txt": []byte("one file"), "other.txt": []byte("another one")}
	v := c.NewVolume(harness.VolumeSpec{ID: "b64", Size: 400 * mib, HostFiles: files})
	script := func(text string) {
		c.MustRunPS(renderPS(text, v.Letter, "n", manyLinks, "name", longLinkName, "first", firstSameHash, "second", secondSameHash),
			5*time.Minute)
		c.Flush(v.Letter)
	}

	script(makeOthersScript)
	script(makeSameHashScript)
	script(deleteOthersScript)
	delete(files, "links/many.txt")
	files["links/"+firstSameHash] = []byte("one file")
	files["links/"+secondSameHash] = []byte("one file")
	v.Remount()
	checkTree(c, v, files.Hash(), "B64, only the two left")

	script(`[IO.File]::Delete('{{l}}:\links\{{first}}')`)
	delete(files, "links/"+firstSameHash)
	v.Eject()
	v.HostCheck()
	v.Insert()
	checkTree(c, v, files.Hash(), "B64, one left")

	script(strings.ReplaceAll(`[IO.File]::Delete('{{l}}:\links\{{first}}')`, "first", "second"))
	delete(files, "links/"+secondSameHash)
	v.Eject()
	v.LastVerify(files.Hash())
}
