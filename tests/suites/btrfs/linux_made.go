// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:    "B1",
		Name:  "btrfs-linux",
		Run:   testLinuxMade,
		Title: "Btrfs as Linux makes it: subvolumes, zstd, lzo and zlib compression, every checksum type; read, changed, and verified by Linux's tools",
	})
}

// linuxProfile is a set of options for creating a filesystem on Linux.
type linuxProfile struct {
	name    string
	options []string
}

var linuxProfiles = []linuxProfile{
	{name: "zstd", options: []string{"--compress", "zstd", "--subvol", "rw:home", "--subvol", "rw:home/inner"}},
	{name: "lzo", options: []string{"--compress", "lzo", "--csum", "xxhash"}},
	{name: "zlib", options: []string{"--compress", "zlib", "--csum", "sha256", "--subvol", "rw:home"}},
	{name: "plain", options: []string{"--csum", "blake2", "-n", "65536"}},
}

// changeLinuxFilesScript changes the middle of files, some of which are compressed, in the root and
// in the subvolumes.
const changeLinuxFilesScript = `
$ErrorActionPreference = 'Stop'
foreach ($n in 'text.txt', 'home\text.txt', 'home\random.bin') {
    $f = [IO.File]::Open("{{l}}:\$n", 'Open', 'ReadWrite')
    $f.Position = 300001
    $b = New-Object byte[] 70000
    for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = 0x5A }
    $f.Write($b, 0, $b.Length)
    $f.Close()
}
[IO.File]::WriteAllText('{{l}}:\home\inner\new.txt', 'Windows')
Remove-Item '{{l}}:\home\gone.txt'
Move-Item '{{l}}:\empty' '{{l}}:\moved'`

func testLinuxMade(c *harness.Ctx) {
	for i, profile := range linuxProfiles {
		c.Logf("B1 %s: mkfs.btrfs %s", profile.name, strings.Join(profile.options, " "))

		c.FS = btrfsfs.New(profile.options...)
		files := createLinuxFiles(c, uint64(7000+i))
		v := c.NewVolume(harness.VolumeSpec{
			ID:        "b1" + profile.name,
			Size:      400 * mib,
			HostFiles: files,
		})

		checkFiles(c, v.Letter, files.Hash(), profile.name)
		c.Logf("B1 %s: %s", profile.name, strings.TrimSpace(runTool(c, "reread", v.Path("text.txt")+" 20")))
		c.MustRunPS(renderPS(changeLinuxFilesScript, v.Letter), 5*time.Minute)
		changeLinuxFiles(files)
		verifyVolume(c, v, files.Hash(), "B1 "+profile.name)
	}
}

func createLinuxFiles(c *harness.Ctx, seed uint64) image.Files {
	text := bytes.Repeat([]byte("the same line again and again, which compresses well\n"), 40000)

	return image.Files{
		"text.txt":                  text,
		"home/text.txt":             text[:700001],
		"home/random.bin":           pattern.Bytes(c.Seed, seed, 3*mib+17),
		"home/inner/ünicöde_日本.txt": []byte("Linux\n"),
		"home/gone.txt":             text[:100000],
		"empty":                     nil,
	}
}

// changeLinuxFiles makes the same changes to files as changeLinuxFilesScript.
func changeLinuxFiles(files image.Files) {
	for _, name := range []string{"text.txt", "home/text.txt", "home/random.bin"} {
		changed := bytes.Clone(files[name])

		copy(changed[300001:370001], bytes.Repeat([]byte{0x5A}, 70000))

		files[name] = changed
	}

	files["home/inner/new.txt"] = []byte("Windows")
	files["moved"] = nil

	delete(files, "home/gone.txt")
	delete(files, "empty")
}
