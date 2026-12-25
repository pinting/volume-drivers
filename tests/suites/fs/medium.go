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
		Run:        testMediumCheck,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests how WinLUKS takes a disk that wants its medium verified",
		Title: "a USB stick that wants its medium verified (after a request that timed out): the volume stays open under writes " +
			"and loses nothing if it's the same one; another medium closes it",
	})
}

// LoadVerifyFilter loads the test VM's filter driver (tests/guest/verifydisk.c) on a disk, below a
// volume mounted from now on. It goes at the end of the test.
func LoadVerifyFilter(c *harness.Ctx, disk int) {
	c.Defer(func() { c.RunPS("sc.exe stop wlverify; sc.exe delete wlverify", 0) })

	out := c.RunPS(fmt.Sprintf(`
sc.exe stop wlverify > $null
sc.exe query wlverify > $null; if ($LASTEXITCODE) { sc.exe create wlverify type= kernel start= demand binPath= %s }
Set-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\wlverify Device '\Device\Harddisk%d\Partition0' -Type String
sc.exe start wlverify; "START=$LASTEXITCODE"`, c.Tool("verifydisk.sys"), disk), time.Minute).Stdout

	c.Expect(strings.Contains(out, "START=0"), "loading the filter driver:\n%s", out)
}

// RequestVerify has the disk want its medium verified: the "same" one, or an "other" one.
func RequestVerify(c *harness.Ctx, medium string) {
	out := c.RunPS(`cmd.exe /c "echo x> \\.\wlverify\`+medium+`" 2>&1 | Out-String; (sc.exe query wlverify | Select-String STATE).Line`, time.Minute).Stdout

	c.Expect(strings.Contains(out, "RUNNING"), "having the medium verified:\n%s", out)
}

func testMediumCheck(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 20, 777777)}
	v := c.NewVolume(harness.VolumeSpec{ID: "f20", Size: 128 * MiB, Removable: true})

	copyFiles(c, v, files)
	v.Unmount()
	LoadVerifyFilter(c, v.Disk)
	v.Mount()

	checkSameMedium(c, v)
	checkLateFiles(c, v)
	checkFiles(c, v, files, "after the medium checks")
	c.ExpectChkdsk(v.Letter)

	// another medium, under writes
	writer := startMediumFsx(c, v, c.Seed+1)

	RequestVerify(c, "other")
	c.WaitNoneOpen(time.Minute, "the volume is still open on another medium")
	c.Guest.Kill(writer)
	v.Unplug()

	// the first one is intact
	c.RunPS("sc.exe stop wlverify", 0)
	v.Insert()
	checkFiles(c, v, files, "after the change of the medium")
	v.Eject()
	v.LastCheck()
}

// startMediumFsx starts an fsx, which checks what it wrote, and lets it run for a while.
func startMediumFsx(c *harness.Ctx, v *harness.Volume, seed uint64) int {
	command := fmt.Sprintf("%s fsx %s %d 1000000 8388608 %s", c.Tool("fsx.exe"), v.Path("fsx.bin"), seed, c.Tool("f20_model.bin"))
	pid := c.Spawn(command,
		c.Tool("f20_fsx.txt"))

	time.Sleep(4 * time.Second)

	return pid
}

// checkSameMedium has the medium verified again and again under writes: it is the same one, and nobody notices.
func checkSameMedium(c *harness.Ctx, v *harness.Volume) {
	writer := startMediumFsx(c, v, c.Seed)

	for i := range 12 {
		RequestVerify(c, "same")
		time.Sleep(time.Second)
		c.Expect(c.Guest.Alive(writer),
			"fsx stopped (medium check %d): %s", i, FindVerdict(c.ReadText(c.Tool("f20_fsx.txt"))))
	}

	status := c.ReadStatus()

	c.Expect(strings.Contains(status, "active"), "the volume was closed although the medium was the same:\n%s", status)
	c.Guest.Kill(writer)
}

// checkLateFiles: data that is still in the cache when the medium is verified isn't lost.
func checkLateFiles(c *harness.Ctx, v *harness.Volume) {
	late := image.Files{}
	text := strings.Repeat("written just before the medium check ", 400)

	for i := range 5 {
		name := fmt.Sprintf("late%d.txt", i)
		late[name] = []byte(text)

		c.MustRunPS(fmt.Sprintf("[IO.File]::WriteAllText('%s', '%s')", v.Path(name), text), 2*time.Minute)
		RequestVerify(c, "same")
	}

	v.Unmount()
	v.Mount()
	checkFiles(c, v, late, "written just before a medium check")
}
