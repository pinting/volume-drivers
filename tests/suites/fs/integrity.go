// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"cmp"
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
		Run:   testInterop,
		Title: "interop: host-made and Windows-formatted volumes across 512e/4Kn disks and LUKS1/LUKS2 formats verified by chkdsk and host reader",
	})

	harness.Register(harness.Test{
		ID:    "F2",
		Name:  "fsx",
		Run:   testFsx,
		Title: "fsx: buffered, unbuffered, write-through, mapped, truncate, and sparse I/O against a model; verified across remount, chkdsk, and host reader",
	})

	harness.Register(harness.Test{
		ID:      "F7",
		Name:    "reboot",
		Run:     testReboot,
		Reboots: true,
		Title:   "orderly reboot with mounted USB and NVMe volumes: no hang, all data intact, volumes clean after reboot",
	})
}

func testInterop(c *harness.Ctx) {
	tree := c.PushTree()
	files := filterHostFiles(c, generateFiles(c, 9000, 0, 1, 4095, 4096, 65537, 1<<20, 5<<20+3))

	for _, spec := range []harness.VolumeSpec{
		{ID: "f1a", Format: luks.Default(), HostMade: true, HostFiles: files},
		{ID: "f1b", Format: luks.LUKS1("aes-cbc-essiv:sha256", 256, "sha256")},
		{ID: "f1c", Format: luks.LUKS2("aes-xts-plain64", 512, 4096), DiskSector: 4096},
		{ID: "f1d", Format: luks.LUKS2("aes-xts-plain64", 256, 4096), HostMade: true, HostFiles: files},
	} {
		spec.Size = 160 * MiB
		what := describeSpec(c, spec)

		c.Logf("F1 %s", what)

		v := c.NewVolume(spec)

		checkFiles(c, v, spec.HostFiles, what+": host-written files")
		c.CopyTree(v.Letter, "tree")
		checkTree(c, v.Path("tree"), tree, what)
		v.FinishWith(image.MergeTrees(tree.AddPrefix("tree"), spec.HostFiles.Hash()))
	}
}

func describeSpec(c *harness.Ctx, spec harness.VolumeSpec) string {
	maker := "Windows"

	if spec.HostMade {
		maker = "host"
	}

	text := fmt.Sprintf("%s: %s-made, disk with %d-byte sectors", spec.ID, maker, cmp.Or(spec.DiskSector, 512))

	if c.Enc.IsEncrypted() {
		text += ", " + spec.Format.String()
	}

	return text
}

func testFsx(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f2", Size: 256 * MiB})
	models := RunSmallFsx(c, v.Letter+":")
	models["fsx.bin"] = RunFsx(c, v.Path("fsx.bin"), c.Seed, 25000, 16*MiB)

	v.Remount()

	want := map[string]string{}

	for file, model := range models {
		want[file] = c.HashFile(model)

		c.Expect(c.HashFile(v.Path(file)) == want[file], "%s differs from its model after a remount", file)
	}

	c.ExpectChkdsk(v.Letter)
	v.Eject()

	extracted := v.ExtractImage()

	defer os.Remove(extracted)

	c.HostCheckFS(extracted, "f2")

	files := c.HostReadFS(extracted)

	for file, hash := range want {
		c.Expect(files[file] == hash, "%s read on the host differs from its model", file)
	}

	v.Done()
}

func testReboot(c *harness.Ctx) {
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

		checkTree(c, v.Path("tree"), tree, v.Letter+": after reboot")
		c.ExpectChkdsk(v.Letter)
	}

	for _, v := range vols {
		v.Eject()
		v.LastVerify(tree.AddPrefix("tree"))
	}
}
