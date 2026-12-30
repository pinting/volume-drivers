// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:   "B2",
		Name: "btrfs-format",
		Run:  testFormats,
		Title: "Windows formats Btrfs (format and mkbtrfs): the new file system is used, reopened, and verified by Linux's tools; " +
			"two volumes at once, of exactly 64 MB, with labels that are and aren't allowed; volumes in use, disks with " +
			"partitions and what Windows needs are refused",
	})
}

//go:embed format_two.ps1
var formatTwoScript string

func testFormats(c *harness.Ctx) {
	tree := c.PushTree()

	for _, program := range []struct{ name, command string }{
		{name: "format", command: `format {{l}}: /FS:Btrfs /Q /Y /V:NEW 2>&1 | Out-String`},
		{name: "asking"}, // mkbtrfs, answering its question
		{name: "mkbtrfs", command: `mkbtrfs.exe {{l}}: NEW /yes 2>&1 | Out-String`},
	} {
		v := c.NewVolume(harness.VolumeSpec{
			ID:        "b2" + program.name[:2],
			Size:      400 * mib,
			HostFiles: image.Files{"old.txt": []byte("old")},
		})

		if program.command == "" {
			c.ExpectAsking("mkbtrfs.exe", v.Letter+": --label NEW", func() {
				c.Expect(c.HashFile(v.Path("old.txt")) == image.Files{"old.txt": []byte("old")}.Hash()["old.txt"], "B2: mkbtrfs has changed a volume without a YES")
			})
		} else {
			rc, out := c.Run(renderPS(program.command, v.Letter), 10*time.Minute)

			c.Expect(rc == 0, "B2 %s failed:\n%s", program.name, report.Tail(out, 2000))
		}

		waitVolume(c, v.Letter)
		c.CopyTree(v.Letter, "tree")
		verifyVolume(c, v, tree.AddPrefix("tree"), "B2 "+program.name)
	}

	checkTwoVolumes(c)
}

// checkTwoVolumes uses format_two.ps1 to format two partitions of exactly 64 MB, which is where the
// second superblock would start.
func checkTwoVolumes(c *harness.Ctx) {
	img := c.Path("b2two.img")

	c.Must(image.CreateSparse(img, 140*mib), "creating the disk")

	defer os.Remove(img)

	disk := strconv.Itoa(c.Attach("b2two", img, harness.DiskOpts{}))
	out := c.MustRunPS(harness.RenderPS(formatTwoScript, map[string]string{
		"disk":   disk,
		"first":  c.NextLetter(),
		"second": c.NextLetter(),
	}), 10*time.Minute)

	c.MustRunPS("Set-Disk -Number "+disk+" -IsOffline $true", time.Minute)
	c.Detach("b2two")

	offsets := regexp.MustCompile(`offset (\d+)`).FindAllStringSubmatch(out, -1)

	c.Expect(len(offsets) == 2, "B2: the partitions' offsets: %s", out)

	first := checkFormatted(c, img, offsets[0][1], formatted{label: "Büro", sectorSize: 4096, nodeSize: 16384})
	second := checkFormatted(c, img, offsets[1][1], formatted{label: "two", sectorSize: 4096, nodeSize: 32768})

	c.Expect(first[0] != second[0] && first[1] != second[1],
		"B2: two volumes have the same UUIDs: %v, %v", first, second)
}

// formatted contains the values from the superblock that depend on how the filesystem was created.
type formatted struct {
	label      string
	sectorSize uint32
	nodeSize   uint32
}

// checkFormatted checks a new filesystem in a partition of 64 MB. It returns the UUIDs of the
// filesystem and its device.
func checkFormatted(c *harness.Ctx, disk, offset string, want formatted) [2]string {
	at, err := strconv.ParseInt(offset, 10, 64)

	c.Must(err, "the partition's offset")

	part, err := image.ReadAt(disk, at, 64*mib)

	c.Must(err, "reading the partition")

	superblock := part[superblockAt:]
	label, _, _ := bytes.Cut(superblock[0x12b:0x22b], []byte{0})
	got := formatted{
		label:      string(label),
		sectorSize: binary.LittleEndian.Uint32(superblock[0x90:]),
		nodeSize:   binary.LittleEndian.Uint32(superblock[0x94:]),
	}

	c.Expect(got == want, "B2: the partition was made as %+v, not %+v", got, want)

	img := c.Path("b2part.img")

	c.Must(os.WriteFile(img, part, 0o644), "writing the partition")
	c.HostCheckFS(img, "B2 "+want.label)
	os.Remove(img)

	return [2]string{fmt.Sprintf("%x", superblock[0x20:0x30]), fmt.Sprintf("%x", superblock[0xc9+66:0xc9+82])}
}
