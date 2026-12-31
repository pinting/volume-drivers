// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:      "B58",
		Name:    "btrfs-convert",
		OnlyEnc: "none",
		Run:     testConvert,
		Title: "a balance that converts the volume to every other profile, one after the other: all of its chunks have the new " +
			"one, the volume says which features it needs, and Linux finds nothing wrong, also with mixed block groups",
	})
}

// conversions are the profiles that a volume on four disks is converted to. The feature is the flag
// that has to be set while there's a chunk with this profile, as systems that don't know it mustn't
// mount the volume.
var conversions = []struct{ profile, feature string }{
	{"dup", ""}, {"raid1", ""}, {"raid1c3", "RAID1C34"}, {"raid10", ""}, {"raid5", "RAID56"}, {"raid1c4", "RAID1C34"},
	{"raid6", "RAID56"}, {"raid0", ""}, {"single", ""},
}

func testConvert(c *harness.Ctx) {
	convertArray(c)
	convertMixed(c)
}

func convertArray(c *harness.Ctx) {
	a := newArray(c, "b58", "single", 4)
	want := image.Files{}

	for i, to := range conversions {
		more := image.Files{
			fmt.Sprintf("large%d.bin", i): pattern.Bytes(c.Seed, uint64(5800+i), 5*mib+i*4099),
			fmt.Sprintf("small%d.bin", i): pattern.Bytes(c.Seed, uint64(5850+i), 700+i),
		}

		putFiles(c, a.letter, more, "")

		for name, data := range more {
			want[name] = data
		}

		runTool(c, "balance", a.letter+" "+to.profile)
		a.remount()
		a.checkFiles(want.Hash(), "converted to "+to.profile)
		a.checkConverted(to.profile, to.feature)
	}

	// btrfs check only finds one disk
	for id := 4; id > 1; id-- {
		runTool(c, "rmdev", fmt.Sprintf("%s %d", a.letter, id))
	}

	a.remount()
	checkDevices(c, a, 1)

	img := a.copyMedium(0)
	checkHostFiles(c, img, want.Hash(), "after all conversions")
	c.Must(os.Remove(img), "removing the copy")
	a.finish()
}

func (a *array) checkConverted(profile, feature string) {
	var devices []string

	for i := range a.disks {
		devices = append(devices, a.copyMedium(i))

		defer os.Remove(devices[i])
	}

	checkProfile(a.c, profile, devices...)

	features, err := btrfsfs.ReadFeatures(devices[0])

	a.c.Must(err, "reading the features")

	for _, name := range []string{"RAID56", "RAID1C34"} {
		has := strings.Contains(features, name+" ")

		a.c.Expect(has == (name == feature), "B58 %s: the feature %s is set: %v (%s)", profile, name, has, features)
	}
}

// checkProfile checks that all chunks have this profile, and that there are some for data, metadata
// and the system.
func checkProfile(c *harness.Ctx, profile string, devices ...string) {
	var kinds []string

	for _, chunk := range readChunks(c, devices...) {
		kind, has, _ := strings.Cut(chunk.Kind, "|")

		if kind == "DATA" && strings.HasPrefix(has, "METADATA") {
			kind, has = "DATA|METADATA", strings.TrimPrefix(strings.TrimPrefix(has, "METADATA"), "|")
		}

		if has == "" {
			has = "single"
		}

		c.Expect(strings.EqualFold(has, profile), "B58 %s: a chunk is %s", profile, chunk.Kind)

		kinds = append(kinds, kind)
	}

	found := strings.Join(kinds, " ")

	for _, kind := range []string{"DATA", "METADATA", "SYSTEM"} {
		c.Expect(strings.Contains(found, kind), "B58 %s: no chunk for %s: %s", profile, kind, found)
	}

	c.Logf("B58 %s: %s", profile, found)
}

// convertMixed does the same with a volume where each block group contains both data and metadata.
func convertMixed(c *harness.Ctx) {
	c.FS = btrfsfs.New("-n", "4096", "-O", "mixed-bg", "-m", "single", "-d", "single")

	for _, profile := range []string{"dup", "single"} {
		v := c.NewVolume(harness.VolumeSpec{ID: "b58" + profile, Size: 512 * mib})
		want := image.Files{
			"large.bin": pattern.Bytes(c.Seed, 5870, 9*mib+1),
			"small.bin": pattern.Bytes(c.Seed, 5871, 900),
		}

		putFiles(c, v.Letter, want, "")
		runTool(c, "balance", v.Letter+" dup")

		if profile == "single" {
			runTool(c, "balance", v.Letter+" single")
		}

		// what is written after this goes to the new chunks as well
		more := pattern.Bytes(c.Seed, 5872, 3*mib+9)
		putFiles(c, v.Letter, image.Files{"after.bin": more}, "")
		want["after.bin"] = more

		v.Eject()

		img := v.ExtractImage()
		checkProfile(c, profile, img)

		for _, chunk := range readChunks(c, img) {
			mixed := strings.Contains(chunk.Kind, "DATA|METADATA") || strings.Contains(chunk.Kind, "SYSTEM")
			c.Expect(mixed, "B58 mixed, %s: a chunk is only %s", profile, chunk.Kind)
		}

		checkHostFiles(c, img, want.Hash(), "mixed, "+profile)
		c.Must(os.Remove(img), "removing the copy")
		v.Done()
	}
}
