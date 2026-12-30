// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package formatting

import (
	_ "embed"
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
	"volume-drivers.test/internal/targets/luks"
)

//go:embed write_all.ps1
var writeAllScript string

// neighbour is a volume that's in use next to the partition that gets formatted.
type neighbour struct {
	fs        fs.FileSystem
	encrypted bool
	place     region
	part      int
	letter    string
	files     image.Tree // what has to be on it
}

func (n *neighbour) String() string {
	if n.encrypted {
		return n.fs.Windows() + " in a container"
	}

	return n.fs.Windows()
}

// busyDisk has volumes of all kinds, and partitions to be formatted between them.
type busyDisk struct {
	c          *harness.Ctx
	path       string
	number     int
	neighbours []*neighbour
	targets    []region
}

const (
	busyID   = "busy"
	busySize = 128 * mib
)

// CheckNeighbours formats partitions while programs write to the volumes before and after them,
// and tries to format these volumes. Their files are then checked on the host.
func CheckNeighbours(c *harness.Ctx, tool Tool) {
	d := createBusyDisk(c)

	d.mount()

	stop := d.write()

	for _, target := range d.targets {
		tool.mustRun(c, fmt.Sprintf("disk%dp%d", d.number, findNumber(c, d.number, target.offset)))
	}

	for _, n := range d.neighbours {
		tool.mustRefuse(c, fmt.Sprintf("disk%dp%d", d.number, n.part), "the partition of "+n.String())
		tool.mustRefuse(c, n.letter+":", n.String())
	}

	stop()

	for _, n := range d.neighbours {
		if n.encrypted {
			c.Close(n.letter + ":")
		}
	}

	eject(c, busyID)

	for _, n := range d.neighbours {
		d.checkFiles(n)
	}

	for _, target := range d.targets {
		tool.checkResult(c, d.path, target.offset, target.size)
	}

	c.Must(os.Remove(d.path), "removing the disk")
	checkArray(c, tool)
}

func createBusyDisk(c *harness.Ctx) *busyDisk {
	d := &busyDisk{c: c, path: c.Path("busy.disk")}

	var parts []image.Part

	for i, name := range []string{"ntfs", "", "ext4", "", "btrfs", "luks"} {
		if name == "" {
			parts = append(parts, image.Part{Size: targetSize, GPT: "8300"})

			continue
		}

		n := &neighbour{part: i + 1, letter: c.NextLetter(), encrypted: name == "luks"}

		if n.encrypted {
			name = "ext4"
		}

		fsys, err := fs.Lookup(name)

		c.Must(err, "file system")

		n.fs = fsys
		parts = append(parts, d.createNeighbour(n))
		d.neighbours = append(d.neighbours, n)

		defer os.Remove(parts[i].Source)
	}

	offsets, err := image.CreateGPTDisk(d.path, parts, int64(len(parts)+1)*(busySize+luks.DataOffset))

	c.Must(err, "creating the disk")

	next := 0

	for i, part := range parts {
		place := region{offsets[i], part.Size}

		if part.Source == "" {
			d.targets = append(d.targets, place)
		} else {
			d.neighbours[next].place = place
			next++
		}
	}

	return d
}

func (d *busyDisk) createNeighbour(n *neighbour) image.Part {
	c := d.c
	files := image.Files{"before.bin": pattern.Bytes(c.Seed, uint64(280+n.part), 3*mib)}
	n.files = files.Hash()

	if n.encrypted {
		container := c.CreateFSContainer("busy6", luks.Default(), busySize, n.fs, files)

		return image.Part{Source: container.Path, Size: busySize + luks.DataOffset, GPT: "8300"}
	}

	img := c.Path(fmt.Sprintf("busy%d.img", n.part))
	typ := "8300"

	if !n.fs.Caps().OwnVolumes {
		typ = "0700"
	}

	c.Must(n.fs.Mkfs(img, busySize, fmt.Sprintf("BUSY%d", n.part), sector, files), "making %s", n)

	return image.Part{Source: img, Size: busySize, GPT: typ}
}

func (d *busyDisk) mount() {
	c := d.c
	d.number = c.Attach(busyID, d.path, harness.DiskOpts{})

	for _, n := range d.neighbours {
		n.part = findNumber(c, d.number, n.place.offset)

		if n.encrypted {
			c.Open(fmt.Sprintf("disk%dp%d", d.number, n.part), harness.Passphrase, "--letter "+n.letter)
		} else if driver, ok := n.fs.(fs.Driver); ok {
			c.Must(driver.MountOwnVolume(c.Guest, d.number, n.part, n.letter), "mounting %s", n)
		} else {
			c.MustRunPS(fmt.Sprintf("$ErrorActionPreference = 'Stop'\nSet-Partition -DiskNumber %d -PartitionNumber %d -NewDriveLetter %s", d.number, n.part, n.letter), time.Minute)
			c.Must(c.Guest.WaitDrive(n.letter, time.Minute), "mounting %s", n)
		}
	}
}

// write starts writing files to all neighbours. The function that it returns ends this, and
// remembers which files there have to be.
func (d *busyDisk) write() func() {
	type result struct {
		out vm.PSResult
		err error
	}

	c := d.c
	file := c.Tool("busy")
	done := make(chan result, 1)

	var letters strings.Builder

	for _, n := range d.neighbours {
		letters.WriteString(n.letter)
	}

	c.Remove(file + ".stop")
	c.Remove(file + ".started")

	go func() {
		out, err := c.Guest.RunPS(harness.RenderPS(writeAllScript, map[string]string{"letters": letters.String(), "file": file}), 15*time.Minute)
		done <- result{out, err}
	}()

	c.WaitFile(file+".started", time.Minute)

	return func() {
		c.MustRunPS("[void](New-Item "+vm.Quote(file+".stop")+")", time.Minute)

		r := <-done

		c.Must(r.err, "writing to the neighbours")
		c.Expect(r.out.Code == 0, "writing to the neighbours failed:\n%s\n%s", r.out.Stdout, r.out.Stderr)

		for _, n := range d.neighbours {
			d.addWritten(n, r.out.Stdout)
			c.Expect(len(n.files) > 2, "%s: nothing was written while formatting:\n%s", n, r.out.Stdout)
			c.Logf("%s: %d files", n, len(n.files))
		}
	}
}

// addWritten reads the lines of write_all.ps1 about this neighbour.
func (d *busyDisk) addWritten(n *neighbour, out string) {
	for _, line := range strings.Split(out, "\n") {
		if fields := strings.Fields(line); len(fields) == 3 && fields[0] == n.letter {
			n.files[fields[1]] = strings.ToLower(fields[2])
		}
	}
}

// checkFiles reads a neighbour on the host.
func (d *busyDisk) checkFiles(n *neighbour) {
	c := d.c
	img := c.Path("neighbour.img")

	defer os.Remove(img)

	os.Remove(img)
	c.Must(image.CopyRegion(d.path, n.place.offset, img, 0, n.place.size, true), "copying the partition")

	if n.encrypted {
		container, err := luks.Read("neighbour", img, []byte(harness.Passphrase))

		c.Must(err, "reading the container next to the target")

		plain := c.Decrypt(container)

		defer os.Remove(plain)

		img = plain
	}

	checkFS(c, n.fs, img, n.String())

	got, err := n.fs.ReadFiles(img, c.Work)

	c.Must(err, "%s: reading the files on the host", n)

	problems := image.CompareTrees(n.files, got)

	c.Expect(len(problems) == 0, "%s: files next to the formatted partition are wrong:\n%s", n, strings.Join(problems, "\n"))
}

// checkArray tries to format the parts of a mounted Btrfs volume on two partitions.
func checkArray(c *harness.Ctx, tool Tool) {
	const size = 256 * mib

	sources := []string{c.Path("array0.img"), c.Path("array1.img")}

	c.Must(btrfsfs.MkfsArray(sources, []int64{size, size}, "ARRAY", "raid0"), "making the file system")

	var parts []image.Part

	for _, source := range sources {
		parts = append(parts, image.Part{Source: source, Size: size, MBR: 0x83})

		defer os.Remove(source)
	}

	path := c.Path("array.disk")
	offsets, err := image.CreateMBRDisk(path, parts, 2*size+2*mib, sector)

	c.Must(err, "creating the disk")

	disk := c.Attach("array", path, harness.DiskOpts{})
	letter := c.NextLetter()

	c.Must((btrfsfs.Btrfs{}).MountOwnVolume(c.Guest, disk, 1, letter), "mounting the array")

	want := c.PushTree()

	c.CopyTree(letter, "tree")

	for _, offset := range offsets {
		tool.mustRefuse(c, fmt.Sprintf("disk%dp%d", disk, findNumber(c, disk, offset)), "a part of a Btrfs volume")
	}

	c.Flush(letter)
	c.MustRunPS("fsutil volume dismount "+letter+": | Out-Null", time.Minute)
	c.Must(c.Guest.WaitDrive(letter, time.Minute), "mounting the array again")

	problems := image.CompareTrees(want, c.HashGuestTree(letter+`:\tree`))

	c.Expect(len(problems) == 0, "files of the array are wrong:\n%s", strings.Join(problems, "\n"))
	c.MustRunPS(fmt.Sprintf("fsutil volume dismount %[1]s: | Out-Null\nmountvol %[1]s: /D", letter), time.Minute)
	c.Detach("array")
	c.Must(os.Remove(path), "removing the disk")
}
