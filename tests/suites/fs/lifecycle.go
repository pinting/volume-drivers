// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
)

// Tests for the lifecycle of encrypted volumes with a mounted filesystem, which are specific to
// WinLUKS.

func init() {
	harness.Register(harness.Test{
		ID:         "F3",
		Name:       "close",
		Run:        testClose,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests WinLUKS close semantics",
		Title:      "close semantics: refused when busy, forced close under active handles/writes keeps FS consistent, repeated mount cycles, forced close racing file creation",
	})

	harness.Register(harness.Test{
		ID:         "F6",
		Name:       "removal",
		Run:        testRemoval,
		Desktop:    true,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests WinLUKS PnP USB removal",
		KeepsNTFS:  true, // this unplugs the disk ten times while files are in use
		Title:      "USB removal with mounted FS: safe removal vetoed when open and succeeds with Explorer showing drive; surprise removal tears down cleanly, also during a forced close; replug works",
	})

	harness.Register(harness.Test{
		ID:         "F11",
		Name:       "explorer-close",
		Run:        testExplorerClose,
		Desktop:    true,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests WinLUKS close while Explorer holds drive handles",
		Title:      "closing while Explorer shows the drive (from Session 0 service and interactive desktop)",
	})

	harness.Register(harness.Test{
		ID:         "F10",
		Name:       "pagefile",
		Run:        testPagefile,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests WinLUKS paging-file refusal",
		Needs:      hasPagingFiles,
		NeedsWhat:  "paging files",
		Title:      "paging file creation on an unlocked volume is refused (contents would outlive the key)",
	})
}

func testClose(c *harness.Ctx) {
	files := image.Files{"keep.bin": pattern.Bytes(c.Seed, 5, 2*MiB+17)}
	keepHash := files.Hash()["keep.bin"]

	v := c.NewVolume(harness.VolumeSpec{ID: "f3", Size: 256 * MiB})

	copyFiles(c, v, files)

	checkBusyClose(c, v, keepHash)
	checkCloseUnderWrites(c, v, keepHash)
	checkMountCycles(c, v)
	checkCloseRacingCreation(c, v, keepHash)

	v.Unplug()
	v.LastCheck()
}

func checkBusyClose(c *harness.Ctx, v *harness.Volume, keepHash string) {
	holder := c.HoldOpen(v.Path("held.txt"))

	defer c.Guest.Kill(holder)

	out := c.CloseExpecting(v.Letter+":", false, 4)

	c.Expect(strings.Contains(out, "in use"), "busy close message: %s", out)
	c.Expect(strings.Contains(c.ReadStatus(), "active"), "volume closed despite open handle")
	c.Expect(c.HashFile(v.Path("keep.bin")) == keepHash, "keep.bin unreadable after refused close")
}

func checkCloseUnderWrites(c *harness.Ctx, v *harness.Volume, keepHash string) {
	holder := c.HoldOpen(v.Path("held2.txt"))

	defer c.Guest.Kill(holder)

	wlog := c.Tool("f3_writer.log")
	writerCmd := harness.RenderPS(`powershell -NoProfile -Command "`+
		`$b = New-Object byte[] 65536; `+
		`$f = [IO.File]::Open('{{path}}','OpenOrCreate','ReadWrite','ReadWrite'); `+
		`while ($true) { try { $f.Write($b, 0, $b.Length); $f.Flush($true); Add-Content {{log}} ok } `+
		`catch { Add-Content {{log}} ('ERR ' + $_.Exception.Message); break }; Start-Sleep -Milliseconds 50 }"`,
		map[string]string{"path": v.Path("writer.bin"), "log": wlog})

	writer, err := c.Guest.Spawn(writerCmd)

	c.Must(err, "starting continuous writer")

	defer c.Guest.Kill(writer)

	c.WaitText(wlog, "ok", time.Minute)
	time.Sleep(2 * time.Second) // give it time to write something
	c.ForceClose(v.Letter + ":")

	text := c.WaitText(wlog, "ERR", time.Minute)

	c.Expect(strings.Contains(text, "ok") && strings.Contains(text, "ERR"),
		"writer should have written, then failed after forced close:\n%s", report.Tail(text, 500))

	c.Expect(c.Guest.Alive(holder), "process holding file died instead of receiving dead handle")

	v.Mount()
	c.ExpectChkdsk(v.Letter)
	c.Expect(c.HashFile(v.Path("keep.bin")) == keepHash, "keep.bin damaged by forced close")
	v.Unmount()
}

func checkMountCycles(c *harness.Ctx, v *harness.Volume) {
	for i := 0; i < 12; i++ {
		v.Mount()
		c.MustRunPS(fmt.Sprintf("Set-Content -LiteralPath %s -Value 'cycle %d' -NoNewline",
			v.Path(fmt.Sprintf("cycle_%d.txt", i)), i), 2*time.Minute)

		v.Unmount()
	}

	v.Mount()

	for i := 0; i < 12; i++ {
		got := strings.TrimSpace(c.ReadText(v.Path(fmt.Sprintf("cycle_%d.txt", i))))

		c.Expect(got == fmt.Sprintf("cycle %d", i), "cycle %d: content lost (%q)", i, got)
	}

	v.Unmount()
}

func checkCloseRacingCreation(c *harness.Ctx, v *harness.Volume, keepHash string) {
	for round := 0; round < 4; round++ {
		v.Mount()

		command := fmt.Sprintf("%s fill %s %d", c.Tool("fsx.exe"), v.Path(fmt.Sprintf("fill%d", round)), c.Seed+uint64(round))
		burst := c.Spawn(command,
			c.Tool("f3_fill.txt"))

		time.Sleep(time.Duration(3+round) * time.Second)
		c.ForceClose(v.Letter + ":")
		time.Sleep(3 * time.Second)
		c.Guest.Kill(burst)

		v.Mount()

		ok, out := c.Chkdsk(v.Letter)

		c.Expect(ok, "forced close during writes (round %d) left %s inconsistent:\n%s",
			round, c.FS.Windows(), report.Tail(out, 2000))

		c.Expect(c.HashFile(v.Path("keep.bin")) == keepHash, "untouched file damaged by forced close during writes")
		c.ForceClose(v.Letter + ":")
	}
}

func testRemoval(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 11, 777777)}
	hashA := files.Hash()["a.bin"]

	v := c.NewVolume(harness.VolumeSpec{ID: "f6", Size: 128 * MiB, Removable: true})

	copyFiles(c, v, files)

	// Safe removal should be vetoed while a file is open.
	holder := c.HoldOpen(v.Path("held.txt"))
	out := c.Eject("f6")

	c.Expect(strings.Contains(out, "EJECT_VETOED"), "safe removal not vetoed with open file:\n%s", out)
	c.Expect(strings.Contains(c.ReadStatus(), "active"), "volume closed despite vetoed removal")
	c.Expect(c.HashFile(v.Path("a.bin")) == hashA, "volume unreadable after vetoed removal")
	c.Guest.Kill(holder)

	// Safe removal should work even if Explorer is showing the drive.
	openExplorer(c, v.Letter, "f6")
	c.EjectIdle("f6")
	c.WaitNoneOpen(30*time.Second, "volume survived safe removal")
	v.Unplug()
	v.HostCheck()

	// Unplug the disk with an open handle, attach it again, and check that the data is intact.
	v.Insert()

	holder = c.HoldOpen(v.Path("held2.txt"))

	v.Unplug()
	c.WaitNoneOpen(30*time.Second, "mounted volume not torn down after surprise removal")
	c.Guest.Kill(holder)

	v.Insert()
	c.Expect(c.HashFile(v.Path("a.bin")) == hashA, "data damaged after surprise removal and replug")
	v.Eject()

	checkRemovalRacingClose(c, v)
	v.Done()
}

// checkRemovalRacingClose unplugs the disk while the volume is being force-closed and programs are
// writing to it. The filesystem might not be able to dismount in this case, but it still has to
// release the deleted volume. The harness checks afterwards that the driver can be unloaded.
func checkRemovalRacingClose(c *harness.Ctx, v *harness.Volume) {
	for round := 0; round < 9; round++ {
		v.Insert()

		writer := c.Spawn(fmt.Sprintf("%s %s %d 1000000 8388608 %s", getFsxCommand(c), v.Path("race.bin"),
			c.Seed+uint64(round), c.Tool("f6_model.bin")), c.Tool("f6_fsx.txt"))

		time.Sleep(4 * time.Second)
		c.Expect(c.Guest.Alive(writer),
			"fsx stopped before the removal (round %d): %s", round, FindVerdict(c.ReadText(c.Tool("f6_fsx.txt"))))

		closer := 0

		if round%3 != 0 { // every third time just unplug the disk

			command := fmt.Sprintf("%s close %s: --force", c.Tool("winluks.exe"), v.Letter)
			closer = c.Spawn(command, c.Tool("f6_close.txt"))

			time.Sleep(time.Duration(round) * 100 * time.Millisecond)
		}

		v.Unplug()
		c.WaitNoneOpen(30*time.Second, fmt.Sprintf("round %d: the volume is still open after a forced close and a removal", round))
		c.Guest.Kill(writer)

		if closer != 0 {
			c.Guest.Kill(closer)
		}
	}
}

func testExplorerClose(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f11", Size: 64 * MiB})

	// Close the volume from session 0 while Explorer is showing the drive.
	openExplorer(c, v.Letter, "service")

	rc, out := c.Winluks("close "+v.Letter+":", vm.WinluksOpts{})

	c.Expect(rc == 0, "closing from Session 0 with Explorer open failed (rc=%d):\n%s", rc, out)

	held := countExplorerHandles(c, v.Letter)

	c.Expect(held == 0, "Explorer still holds %d handle(s) on closed drive (-1: unknown)", held)

	// Close the volume from the user's desktop.
	v.Mount()
	openExplorer(c, v.Letter, "desktop")

	outFile := c.Tool("f11_close.txt")
	command := fmt.Sprintf("%s close %s: > %s 2>&1", c.Tool("winluks.exe"), v.Letter, outFile)
	rc, err := c.Guest.RunInteractive(command, true, 5*time.Minute)

	c.Must(err, "closing from desktop")
	c.Expect(rc == 0, "closing from desktop with Explorer open failed (rc=%d):\n%s", rc, c.ReadText(outFile))
	c.ExpectNoneOpen("volume remained open after desktop close")
}

func testPagefile(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f10", Size: 128 * MiB})
	out := c.RunPS(fmt.Sprintf("& %s pagefile %s 64", c.Tool("fsx.exe"), v.Path("pagefile.sys")), 0).Stdout

	c.Expect(strings.Contains(out, "PAGEFILE_REFUSED"), "paging file allowed on unlocked volume:\n%s", out)
	v.Finish()
}
