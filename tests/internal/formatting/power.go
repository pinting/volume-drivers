// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package formatting

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/targets/luks"
)

const (
	flushTime = 400 * time.Millisecond // long enough for several copies during each flush
	maxCuts   = 60
)

// CheckPowerCuts copies the disk many times while the program is formatting it, in the state that a
// power cut could leave it in. There has to be either nothing on the partition yet or a volume
// without any errors.
func CheckPowerCuts(c *harness.Ctx, tool Tool) {
	old, path := c.Path("power.old"), c.Path("power.disk")

	defer os.Remove(old)

	c.Must(os.WriteFile(old, pattern.Bytes(c.Seed, 295, targetSize), 0o644), "writing old data")

	offsets, err := image.CreateMBRDisk(path, []image.Part{{Source: old, Size: targetSize, MBR: 0x83}}, targetSize+2*mib, sector)

	c.Must(err, "creating the disk")

	cache := c.CacheDisk("power", path, sector)
	disk := c.Attach("power", path, harness.DiskOpts{Cache: cache})
	device := fmt.Sprintf("disk%dp%d", disk, findNumber(c, disk, offsets[0]))

	cache.SetFlushTime(flushTime)

	before := cache.Stats()
	stop, done := make(chan struct{}), make(chan error, 1)

	var cuts []string

	go func() {
		kept := []float64{0.5, 0, 0.9, 0.1}
		last := before.Writes + before.FUAWrites

		for len(cuts) < maxCuts {
			select {
			case <-stop:
				done <- nil

				return
			case <-time.After(50 * time.Millisecond):
			}

			// nothing has changed until the program starts writing
			if s := cache.Stats(); s.Writes+s.FUAWrites == last {
				continue
			}

			cut := c.Path(fmt.Sprintf("cut%d.disk", len(cuts)))

			if _, err := cache.CopyAfterCut(cut, c.Seed+uint64(len(cuts)), kept[len(cuts)%len(kept)]); err != nil {
				done <- err

				return
			}

			cuts = append(cuts, cut)
		}

		done <- nil
	}()

	tool.mustRun(c, device)
	close(stop)
	c.Must(<-done, "copying the disk")

	// the program says it's done, so nothing may get lost any more
	final := c.Path("final.disk")
	_, err = cache.CopyAfterCut(final, c.Seed, 0)

	c.Must(err, "copying the disk")
	c.Logf("%s: %d flushes, %d copies", tool.Name, cache.Stats().Flushes-before.Flushes, len(cuts))
	c.Expect(len(cuts) > 0, "%s: the disk wasn't copied while formatting", tool.Name)

	found := 0

	for i, cut := range cuts {
		if tool.checkCut(c, cut, offsets[0], fmt.Sprintf("a power cut at copy %d of %d", i+1, len(cuts))) {
			found++
		}

		c.Must(os.Remove(cut), "removing a copy")
	}

	c.Logf("%s: %d of %d copies have a volume, without errors", tool.Name, found, len(cuts))
	c.Expect(tool.checkCut(c, final, offsets[0], "a power cut after formatting"), "%s: a power cut after formatting loses the volume", tool.Name)
	c.Must(os.Remove(final), "removing a copy")
	eject(c, "power")
	c.Must(os.Remove(path), "removing the disk")
}

// checkCut returns false if there's nothing on the partition. If there's something, it has to be
// whole.
func (t Tool) checkCut(c *harness.Ctx, disk string, offset int64, when string) bool {
	img := c.Path("cut.img")

	defer os.Remove(img)

	os.Remove(img)
	c.Must(image.CopyRegion(disk, offset, img, 0, targetSize, true), "copying the partition")

	if !t.hasSignature(c, img) {
		return false
	}

	if t.fs == "" {
		_, err := luks.Read("cut", img, []byte(passphrase))

		c.Must(err, "%s: %s: the container can't be opened", t.Name, when)

		return true
	}

	fsys, err := fs.Lookup(t.fs)

	c.Must(err, "file system")
	checkFS(c, fsys, img, t.Name+", "+when)

	return true
}

// hasSignature returns whether there's a valid superblock or header. A torn one doesn't count, as
// its checksum is wrong and nobody would mount it.
func (t Tool) hasSignature(c *harness.Ctx, img string) bool {
	args := []string{"cryptsetup", "isLuks", img}

	switch t.fs {
	case "ext4":
		args = []string{"dumpe2fs", "-h", img}
	case "btrfs":
		args = []string{"btrfs", "inspect-internal", "dump-super", img}
	}

	r, err := hostexec.Run(nil, time.Minute, args...)

	c.Must(err, "looking for a volume")

	if t.fs == "btrfs" {
		return r.Code == 0 && strings.Count(r.Output(), "[match]") >= 2 // the checksum and the magic
	}

	return r.Code == 0
}
