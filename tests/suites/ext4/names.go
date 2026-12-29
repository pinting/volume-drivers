// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:    "E3",
		Name:  "ext4-names",
		Run:   testNames,
		Title: "names: UTF-8, invalid UTF-8, Windows-forbidden chars, 255-byte names, a/A siblings, reserved device names, trailing dots/spaces (read and write round-trip)",
	})
}

// edgeNames contains names of files created by Linux. The contents of each file are its index.
var edgeNames = []string{
	"日本語のファイル名", "emoji 🎉🦀", "e\u0301 combining", "é precomposed", "Ελληνικά", "עברית", "한국어",
	"bad \xff\xfe bytes", "lone \xc3", "\xed\xa0\x80 surrogate",
	"a:b", "q?", "star*", "pipe|", "lt<gt>", "quote\"", "back\\slash", "ctl\x01\x1f",
	strings.Repeat("n", 255), strings.Repeat("ü", 127) + "x",
	"case", "CASE", "Case",
	"CON", "nul.txt", "com1", "LPT9.log", "AUX",
	"trailing dot.", "trailing space ", " leading space", "..dots", "...",
	"$MFT", "$Extend", "desktop.ini", "~$lock",
}

const namesScript = `
$r = @()
$r += "exact="     + (Get-Content -LiteralPath '{{l}}:\case')
$r += "upper="     + (Get-Content -LiteralPath '{{l}}:\CASE')
$r += "ci="        + (Get-Content -LiteralPath '{{l}}:\日本語のファイル名')
$r += "unique-ci=" + (Get-Content -LiteralPath '{{l}}:\ελληνικά' -ErrorAction SilentlyContinue)
$r += "con="       + [IO.File]::ReadAllText('\\?\{{l}}:\CON')
$r += "count="     + (Get-ChildItem -LiteralPath '{{l}}:\' -Force).Count
$r += "wild="      + ((Get-ChildItem -Path '{{l}}:\ca*' -Force | Sort-Object Name -CaseSensitive | ForEach-Object Name) -join ',')
$r
`

func testNames(c *harness.Ctx) {
	part := makePartition(c, "e3", createNames(c), 64)
	want := readHostTree(c, part.image, 512)

	c.Expect(len(want) >= len(edgeNames), "host core read %d entries, expected >= %d", len(want), len(edgeNames))

	d := newDisk(c, "e3", "E3 names", part)

	checkNamesFromLinux(c, d, want)

	// Create files in Windows with Unicode names, escapes, 255 bytes and reserved names, and rename
	// one by only changing the case.
	d.attach(harness.DiskOpts{NVMe: true})
	d.runTool("NAMES_OK", `names {{l}}:\win_names`, 5*time.Minute)
	d.finish(d.readTree())
}

// createNames creates the files in a directory and returns its path.
func createNames(c *harness.Ctx) string {
	dir := c.Path("e3src")
	nested := filepath.Join(dir, "sub dir.", "ünï")

	os.RemoveAll(dir)
	c.Must(os.MkdirAll(nested, 0o755), "creating %s", nested)
	c.Must(os.WriteFile(filepath.Join(nested, "deep\xff"), []byte("deep"), 0o644), "write deep")

	for i, name := range edgeNames {
		c.Must(os.WriteFile(filepath.Join(dir, name), []byte(strconv.Itoa(i)), 0o644), "writing %q", name)
	}

	return dir
}

// checkNamesFromLinux checks that all files are visible on a read-only disk and can be opened.
func checkNamesFromLinux(c *harness.Ctx, d *testDisk, want ext4img.Tree) {
	hash := hashImage(c, d.path)

	d.attach(harness.DiskOpts{ReadOnly: true})
	checkTree(c, d.what, want, d.readTree())

	out := d.runPS(namesScript, 5*time.Minute)

	for item, name := range map[string]string{
		"exact":     "case",
		"upper":     "CASE",
		"ci":        "日本語のファイル名",
		"unique-ci": "Ελληνικά",
		"con":       "CON",
	} {
		line := fmt.Sprintf("%s=%d", item, slices.Index(edgeNames, name))

		c.Expect(strings.Contains(out, line+"\r\n") || strings.Contains(out, line+"\n"),
			"E3 names: expected %q in:\n%s", line, out)
	}

	c.Detach(d.id)
	checkUnchanged(c, d.path, hash, "E3 names read-only")
}
