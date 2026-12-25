// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
	"volume-drivers.test/suites/fs"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:      "B9",
		Name:    "btrfs-power-cut",
		OnlyFS:  "btrfs",
		Run:     powerCut,
		Reboots: true,
		Title:   "power cuts with a volatile disk cache under file operations: the file system stays consistent, and what WinBtrfs has committed is there",
	})

	harness.Register(harness.Test{
		ID:      "B7",
		Name:    "btrfs-removal",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     removal,
		Reboots: true,
		Title:   "a fixed disk pulled out with Btrfs in use: it comes back with what was flushed; WinBtrfs can be uninstalled after another such removal",
	})
}

// powerCut cuts the power three times, on one volume. What programs were told is safe has to be there, and what
// nobody flushed but is older than WinBtrfs' commit interval of 30 s.
func powerCut(c *harness.Ctx) {
	tree := c.PushTree()
	v := c.NewVolume(harness.VolumeSpec{ID: "b9", Size: 4 << 30, Cached: true})

	c.CopyTree(v.Letter, "tree")

	want := tree.AddPrefix("tree")

	for i := 0; i < 3; i++ {
		dir := fmt.Sprintf("j%d", i)

		c.MustRunPS("New-Item -ItemType Directory "+v.Path(dir)+" | Out-Null", time.Minute)
		time.Sleep(40 * time.Second)

		j := fs.StartJournal(c, v, []string{"journal", "through"}[i%2], dir+"f", c.Seed+uint64(i))

		time.Sleep(time.Duration(37+i*6) * time.Second)
		j.ExpectRunning()

		res, err := c.VM.PowerCut([]*nbdcache.Server{v.Cache}, c.Seed+uint64(i), 0.5)

		c.Must(err, "power cut")
		c.Logf("B9 power cut %d: %v", i+1, res)
		v.Rediscover()
		v.Mount()

		got := c.HashGuestTree(v.Path("tree"))
		p := image.CompareTrees(tree, got)

		c.Expect(len(p) == 0, "B9: files older than the commit interval differ after power cut %d: %s", i+1, report.Head(strings.Join(p, "; "), 1500))
		c.Expect(strings.Contains(c.RunPS("Test-Path "+v.Path(dir), time.Minute).Stdout, "True"),
			"B9: a directory older than the commit interval is gone after power cut %d", i+1)

		j.Check()
		c.MustRunPS(fmt.Sprintf("Remove-Item -Recurse -Force %s, %sf", v.Path(dir), v.Path(dir)), 5*time.Minute)
	}

	v.Eject()
	v.Cache.Stop()
	v.LastVerify(want)
}

func removal(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 7300, 3*mib)}
	// a USB disk that isn't removable media: Windows takes it for a fixed disk, and QEMU pulls it out at once (an
	// NVMe disk's unplug only asks the guest, which refuses while fsx has its file open)
	v := c.NewVolume(harness.VolumeSpec{ID: "b7", Size: 400 * mib, HostFiles: files})
	want := files.Hash()
	write := func(name string) {
		c.MustRunPS(fmt.Sprintf(`$f = [IO.File]::Create('%s'); $b = New-Object byte[] 1000000; $f.Write($b, 0, $b.Length); $f.Flush($true); $f.Close(); Write-VolumeCache %s`, v.Path(name), v.Letter), 2*time.Minute)

		want[name] = image.HashBytes(make([]byte, 1000000))
	}

	pull := func(name string) {
		write(name)

		pid := c.Spawn(fmt.Sprintf("%s fsx %s 1 100000000 16777216 %s", c.Tool("fsx.exe"), v.Path("busy.bin"), c.Tool("b7_model.bin")), c.Tool("b7_fsx.txt"))

		time.Sleep(10 * time.Second)
		v.Unplug()
		time.Sleep(15 * time.Second)
		c.Guest.Kill(pid)
	}

	pull("flushed1.bin")
	v.HostCheck()
	v.Insert()

	got := c.HashGuestTree(v.Letter + `:\`)

	delete(got, "busy.bin")

	p := image.CompareTrees(want, got)

	c.Expect(len(p) == 0, "B7: back again, the files differ: %s", report.Head(strings.Join(p, "; "), 1500))

	pull("flushed2.bin")
	v.HostCheck()

	rc, out := c.Run(btrfsfs.UninstallCommand, 10*time.Minute)

	c.Expect(rc == 0, "B7: uninstalling after the removal:\n%s", report.Tail(out, 2000))
	c.Must(c.VM.Reboot(), "rebooting")

	out = c.RunPS(`'SERVICE=' + [bool](Get-Service btrfs -ErrorAction SilentlyContinue)`, time.Minute).Stdout

	c.Expect(strings.Contains(out, "SERVICE=False"), "B7: WinBtrfs is still there: %s", out)
	v.Done()
}
