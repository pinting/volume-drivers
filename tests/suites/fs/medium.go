// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:         "F20",
		Name:       "medium-check",
		Run:        mediumCheck,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests how WinLUKS takes a disk that wants its medium verified",
		Title: "a USB stick that wants its medium verified (after a request that timed out): the volume stays open under writes " +
			"and loses nothing if it's the same one; another medium closes it",
	})
}

// LoadVerifydisk loads the test VM's filter driver (tests/guest/verifydisk.c) on a disk, below a
// volume mounted from now on. It goes at the end of the test.
func LoadVerifydisk(c *harness.Ctx, disk int) {
	c.Defer(func() { c.RunPS("sc.exe stop wlverify; sc.exe delete wlverify", 0) })

	out := c.RunPS(fmt.Sprintf(`
sc.exe stop wlverify > $null
sc.exe query wlverify > $null; if ($LASTEXITCODE) { sc.exe create wlverify type= kernel start= demand binPath= %s }
Set-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\wlverify Device '\Device\Harddisk%d\Partition0' -Type String
sc.exe start wlverify; "START=$LASTEXITCODE"`, c.Tool("verifydisk.sys"), disk), time.Minute).Stdout

	c.Expect(strings.Contains(out, "START=0"), "loading the filter driver:\n%s", out)
}

// VerifyWanted has the disk want its medium verified: the "same" one, or an "other" one.
func VerifyWanted(c *harness.Ctx, medium string) {
	out := c.RunPS(`cmd.exe /c "echo x> \\.\wlverify\`+medium+`" 2>&1 | Out-String; (sc.exe query wlverify | Select-String STATE).Line`, time.Minute).Stdout

	c.Expect(strings.Contains(out, "RUNNING"), "having the medium verified:\n%s", out)
}

func mediumCheck(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 20, 777777)}
	hashA := files.Tree()["a.bin"]
	v := c.NewVolume(harness.VolumeSpec{ID: "f20", Size: 128 * MiB, Removable: true})

	putFiles(c, v, files)
	v.Unmount()
	LoadVerifydisk(c, v.Disk)
	v.Mount()

	// the same medium, with fsx checking what it wrote
	out := c.Tool("f20_fsx.txt")
	fsx := func(seed uint64) int {
		return c.Spawn(fmt.Sprintf("%s fsx %s %d 1000000 8388608 %s", c.Tool("fsx.exe"), v.Path("fsx.bin"), seed, c.Tool("f20_model.bin")), out)
	}

	writer := fsx(c.Seed)

	time.Sleep(4 * time.Second)

	for i := 0; i < 12; i++ {
		VerifyWanted(c, "same")
		time.Sleep(time.Second)
		c.Expect(c.Guest.Alive(writer), "fsx stopped (medium check %d): %s", i, FsxVerdict(c.ReadText(out)))
	}

	c.Expect(strings.Contains(c.ReadStatus(), "active"), "the volume was closed although the medium was the same:\n%s", c.ReadStatus())
	c.Guest.Kill(writer)

	// data that is still in the cache when it happens
	text := strings.Repeat("written just before the medium check ", 400)

	for i := 0; i < 5; i++ {
		c.MustRunPS(fmt.Sprintf("[IO.File]::WriteAllText('%s', '%s')", v.Path(fmt.Sprintf("late%d.txt", i)), text), 2*time.Minute)
		VerifyWanted(c, "same")
	}

	v.Unmount()
	v.Mount()
	c.Expect(c.HashFile(v.Path("a.bin")) == hashA, "a file damaged by the medium checks")

	for i := 0; i < 5; i++ {
		c.Expect(strings.TrimSpace(c.ReadText(v.Path(fmt.Sprintf("late%d.txt", i)))) == strings.TrimSpace(text), "late%d.txt lost or damaged", i)
	}

	c.ExpectChkdsk(v.Letter)

	// another medium, under writes
	writer = fsx(c.Seed + 1)

	time.Sleep(4 * time.Second)
	VerifyWanted(c, "other")
	c.WaitNoneOpen(time.Minute, "the volume is still open on another medium")
	c.Guest.Kill(writer)
	v.Unplug()

	// the first one is intact
	c.RunPS("sc.exe stop wlverify", 0)
	v.Insert()
	c.Expect(c.HashFile(v.Path("a.bin")) == hashA, "a file damaged by the change of the medium")
	v.Eject()
	v.LastCheck()
}
