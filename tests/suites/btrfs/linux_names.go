// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:   "B66",
		Name: "btrfs-linux-names",
		Run:  testLinuxNames,
		Title: "names from Linux: symlinks to folders with emoji, and files whose names end in the middle of a character; " +
			"Windows opens and deletes them, and Linux's tools find what is left",
	})
}

// listNamesScript prints the characters of each name in the folder in hexadecimal and what is in the file.
const listNamesScript = `
$ErrorActionPreference = 'Stop'
Get-ChildItem -LiteralPath '{{l}}:\broken' | ForEach-Object {
    (($_.Name.ToCharArray() | ForEach-Object { '{0:x}' -f [int]$_ }) -join '.') + '=' + [IO.File]::ReadAllText($_.FullName)
}
foreach ($link in 'link', 'long') {
    $link + '=' + [IO.File]::ReadAllText("{{l}}:\$link")
    $target = "$((Get-Item -LiteralPath "{{l}}:\$link").Target)"
    "$link target=" + ($target -replace '[^\x20-\x7e]', '?')
}
[IO.File]::Delete("{{l}}:\broken\a$([char]0xfffd)$([char]0xfffd)")`

// testLinuxNames checks names that Windows can't have made. The driver used to read beyond the end of
// the shortest ones, and left the last slashes of a symlink's target as they are if there was an
// emoji before them.
func testLinuxNames(c *harness.Ctx) {
	const folder = "\U0001f600\U0001f600\U0001f600"

	files := image.Files{
		folder + "/a":                 []byte("smile"),
		folder + "/b/c/d":             []byte("deeper"),
		"broken/\xe2":                 []byte("one"),
		"broken/\xf0\x9f":             []byte("two"),
		"broken/a\xe2\x82":            []byte("three"),
		"broken/\xe2\x82\xac\xf0\x9f": []byte("euro"),
	}

	c.FS = btrfsfs.New().WithLinks(map[string]string{"link": folder + "/a", "long": "./" + folder + "/b/c/d"})
	v := c.NewVolume(harness.VolumeSpec{ID: "b66", Size: 400 * mib, HostFiles: files})
	out := strings.ReplaceAll(c.MustRunPS(renderPS(listNamesScript, v.Letter), 2*time.Minute), "\r", "")

	for _, want := range []string{
		"fffd=one", "fffd.fffd=two", "61.fffd.fffd=three", "20ac.fffd.fffd=euro",
		"link=smile", `link target=??????\a`, "long=deeper", `long target=.\??????\b\c\d`,
	} {
		c.Expect(strings.Contains("\n"+out, "\n"+want+"\n"), "B66: no line %q in:\n%s", want, out)
	}

	delete(files, "broken/a\xe2\x82")
	v.Eject()

	want := files.Hash()
	want["link"] = "symlink:" + folder + "/a"
	want["long"] = "symlink:./" + folder + "/b/c/d"

	v.LastVerify(want)
}
