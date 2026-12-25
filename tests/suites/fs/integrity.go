// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	harness.Register(harness.Test{
		ID:    "F1",
		Name:  "interop",
		Run:   interop,
		Title: "interop: host-made and Windows-formatted volumes across 512e/4Kn disks and LUKS1/LUKS2 formats verified by chkdsk and host reader",
	})

	harness.Register(harness.Test{
		ID:    "F2",
		Name:  "fsx",
		Run:   fsxTest,
		Title: "fsx: buffered, unbuffered, write-through, mapped, truncate, and sparse I/O against a model; verified across remount, chkdsk, and host reader",
	})

	harness.Register(harness.Test{
		ID:      "F7",
		Name:    "reboot",
		Run:     reboot,
		Reboots: true,
		Title:   "orderly reboot with mounted USB and NVMe volumes: no hang, all data intact, volumes clean after reboot",
	})
}

func interop(c *harness.Ctx) {
	tree := c.PushTree()
	cases := []struct {
		id         string
		format     luks.Format
		diskSector int
		hostMade   bool
	}{
		{"a", luks.Default(), 512, true},
		{"b", luks.LUKS1("aes-cbc-essiv:sha256", 256, "sha256"), 512, false},
		{"c", luks.LUKS2("aes-xts-plain64", 512, 4096), 4096, false},
		{"d", luks.LUKS2("aes-xts-plain64", 256, 4096), 512, true},
	}

	files := hostFiles(c, fileSet(c, 9000, 0, 1, 4095, 4096, 65537, 1<<20, 5<<20+3))

	for _, tc := range cases {
		origin := "Windows"

		if tc.hostMade {
			origin = "host"
		}

		desc := fmt.Sprintf("%s (%s-made, %d-byte sectors", tc.id, origin, tc.diskSector)

		if c.Enc.IsEncrypted() {
			desc += ", " + tc.format.String()
		}

		desc += ")"

		c.Logf("F1 %s", desc)

		spec := harness.VolumeSpec{
			ID:         "f1" + tc.id,
			Size:       160 * MiB,
			Format:     tc.format,
			DiskSector: tc.diskSector,
			HostMade:   tc.hostMade,
		}

		if tc.hostMade {
			spec.HostFiles = files
		}

		v := c.NewVolume(spec)

		want := tree.AddPrefix("tree")

		if tc.hostMade && files != nil {
			expectFiles(c, v, files, desc+": host-written files")

			want = image.MergeTrees(want, files.Hash())
		}

		c.CopyTree(v.Letter, "tree")
		expectTree(c, v.Path("tree"), tree, desc)
		v.FinishWith(want)
	}
}

func fsxTest(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f2", Size: 256 * MiB})
	models := FsxSmall(c, v.Letter+":")
	models["fsx.bin"] = Fsx(c, v.Path("fsx.bin"), c.Seed, 25000, 16*MiB)

	v.Remount()

	want := map[string]string{}

	for file, model := range models {
		want[file] = c.HashFile(model)

		c.Expect(c.HashFile(v.Path(file)) == want[file], "%s differs from its model after a remount", file)
	}

	c.ExpectChkdsk(v.Letter)

	v.Eject()

	img := v.ExtractImage()

	defer os.Remove(img)

	c.HostCheckFS(img, "f2")

	got := c.HostReadFS(img)

	for file, hash := range want {
		c.Expect(got[file] == hash, "%s read on the host differs from its model", file)
	}

	v.Done()
}

func reboot(c *harness.Ctx) {
	tree := c.PushTree()
	vols := []*harness.Volume{
		c.NewVolume(harness.VolumeSpec{ID: "f7u", Size: 160 * MiB}),
		c.NewVolume(harness.VolumeSpec{ID: "f7n", Size: 160 * MiB, NVMe: true, Format: luks.LUKS1("aes-xts-plain64", 512, "sha256")}),
	}

	for _, v := range vols {
		c.CopyTree(v.Letter, "tree")
	}

	t0 := time.Now()

	c.Must(c.VM.Reboot(), "rebooting with mounted volumes")
	c.Logf("reboot with %d mounted volumes took %.0f s", len(vols), time.Since(t0).Seconds())

	for _, v := range vols {
		v.Rediscover()
		v.Mount()

		dirtyOut := c.RunPS(fmt.Sprintf("fsutil dirty query %s:", v.Letter), 0).Stdout

		c.Expect(strings.Contains(dirtyOut, "NOT Dirty"), "%s: is dirty after orderly reboot: %s",
			v.Letter, report.Tail(dirtyOut, 300))

		expectTree(c, v.Path("tree"), tree, v.Letter+": after reboot")
		c.ExpectChkdsk(v.Letter)
	}

	for _, v := range vols {
		v.Eject()
		v.LastVerify(tree.AddPrefix("tree"))
	}
}
