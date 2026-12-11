// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
)

// Encrypted volume lifecycle tests with a mounted file system (WinLUKS-specific).

func init() {
	harness.Register(harness.Test{
		ID:         "F3",
		Name:       "close",
		Run:        closeSemantics,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests WinLUKS close semantics",
		Title:      "close semantics: refused when busy, forced close under active handles/writes keeps FS consistent, repeated mount cycles, forced close racing file creation",
	})
	harness.Register(harness.Test{
		ID:         "F6",
		Name:       "removal",
		Run:        removal,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests WinLUKS PnP USB removal",
		Title:      "USB removal with mounted FS: safe removal vetoed when open and succeeds with Explorer showing drive; surprise removal tears down cleanly, also during a forced close; replug works",
	})
	harness.Register(harness.Test{
		ID:         "F11",
		Name:       "explorer-close",
		Run:        explorerClose,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests WinLUKS close while Explorer holds drive handles",
		Title:      "closing while Explorer shows the drive (from Session 0 service and interactive desktop)",
	})
	harness.Register(harness.Test{
		ID:         "F10",
		Name:       "pagefile",
		Run:        pagefile,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests WinLUKS paging-file refusal",
		Needs:      pagingFiles,
		NeedsWhat:  "paging files",
		Title:      "paging file creation on an unlocked volume is refused (contents would outlive the key)",
	})
}

func closeSemantics(c *harness.Ctx) {
	files := image.Files{"keep.bin": pattern.Bytes(c.Seed, 5, 2*MiB+17)}
	keepHash := files.Tree()["keep.bin"]

	v := c.NewVolume(harness.VolumeSpec{ID: "f3", Size: 256 * MiB})
	putFiles(c, v, files)

	testBusyCloseRefused(c, v, keepHash)
	testForcedCloseUnderActiveWrites(c, v, keepHash)
	testRepeatedMountCycles(c, v)
	testForcedCloseRacingCreation(c, v, keepHash)

	v.Unplug()
	v.HostCheck()
	v.Done()
}

func testBusyCloseRefused(c *harness.Ctx, v *harness.Volume, keepHash string) {
	holder, err := c.G.HoldOpen(v.Path("held.txt"), 10*time.Minute)
	c.Must(err, "holding file open")
	defer c.G.Kill(holder)

	out := c.CloseRC(v.Letter+":", false, 4)
	c.Expect(strings.Contains(out, "in use"), "busy close message: %s", out)
	c.Expect(strings.Contains(c.Status(), "active"), "volume closed despite open handle")
	c.Expect(c.SHA(v.Path("keep.bin")) == keepHash, "keep.bin unreadable after refused close")
}

func testForcedCloseUnderActiveWrites(c *harness.Ctx, v *harness.Volume, keepHash string) {
	holder, err := c.G.HoldOpen(v.Path("held2.txt"), 10*time.Minute)
	c.Must(err, "holding file open")
	defer c.G.Kill(holder)

	wlog := c.Tool("f3_writer.log")
	writerCmd := harness.RenderPS(`powershell -NoProfile -Command "`+
		`$b = New-Object byte[] 65536; `+
		`$f = [IO.File]::Open('{{path}}','OpenOrCreate','ReadWrite','ReadWrite'); `+
		`while ($true) { try { $f.Write($b, 0, $b.Length); $f.Flush($true); Add-Content {{log}} ok } `+
		`catch { Add-Content {{log}} ('ERR ' + $_.Exception.Message); break }; Start-Sleep -Milliseconds 50 }"`,
		map[string]string{"path": v.Path("writer.bin"), "log": wlog})
	writer, err := c.G.Spawn(writerCmd)
	c.Must(err, "starting continuous writer")
	defer c.G.Kill(writer)

	time.Sleep(5 * time.Second)
	c.ForceClose(v.Letter + ":")
	time.Sleep(5 * time.Second)

	text := c.Text(wlog)
	c.Expect(strings.Contains(text, "ok") && strings.Contains(text, "ERR"),
		"writer should have written, then failed after forced close:\n%s", report.Tail(text, 500))
	c.Expect(c.G.Alive(holder), "process holding file died instead of receiving dead handle")

	v.Mount()
	c.ExpectChkdsk(v.Letter)
	c.Expect(c.SHA(v.Path("keep.bin")) == keepHash, "keep.bin damaged by forced close")
	v.Unmount()
}

func testRepeatedMountCycles(c *harness.Ctx, v *harness.Volume) {
	for i := 0; i < 12; i++ {
		v.Mount()
		c.MustPS(fmt.Sprintf("Set-Content -LiteralPath %s -Value 'cycle %d' -NoNewline",
			v.Path(fmt.Sprintf("cycle_%d.txt", i)), i), 2*time.Minute)
		v.Unmount()
	}
	v.Mount()
	for i := 0; i < 12; i++ {
		got := strings.TrimSpace(c.Text(v.Path(fmt.Sprintf("cycle_%d.txt", i))))
		c.Expect(got == fmt.Sprintf("cycle %d", i), "cycle %d: content lost (%q)", i, got)
	}
	v.Unmount()
}

func testForcedCloseRacingCreation(c *harness.Ctx, v *harness.Volume, keepHash string) {
	for round := 0; round < 4; round++ {
		v.Mount()
		burst := c.Spawn(fmt.Sprintf("%s fill %s %d", c.Tool("fsx.exe"), v.Path(fmt.Sprintf("fill%d", round)), c.Seed+uint64(round)),
			c.Tool("f3_fill.txt"))
		time.Sleep(time.Duration(3+round) * time.Second)
		c.ForceClose(v.Letter + ":")
		time.Sleep(3 * time.Second)
		c.G.Kill(burst)

		v.Mount()
		ok, out := c.Chkdsk(v.Letter)
		c.Expect(ok, "forced close during writes (round %d) left %s inconsistent:\n%s",
			round, c.FS.Windows(), report.Tail(out, 2000))
		c.Expect(c.SHA(v.Path("keep.bin")) == keepHash, "untouched file damaged by forced close during writes")
		c.ForceClose(v.Letter + ":")
	}
}

func removal(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 11, 777777)}
	hashA := files.Tree()["a.bin"]

	v := c.NewVolume(harness.VolumeSpec{ID: "f6", Size: 128 * MiB, Removable: true})
	putFiles(c, v, files)

	// Safe removal vetoed while a file is open.
	holder, err := c.G.HoldOpen(v.Path("held.txt"), 10*time.Minute)
	c.Must(err, "holding file open")
	out := ejector(c, "f6")
	c.Expect(strings.Contains(out, "EJECT_VETOED"), "safe removal not vetoed with open file:\n%s", out)
	c.Expect(strings.Contains(c.Status(), "active"), "volume closed despite vetoed removal")
	c.Expect(c.SHA(v.Path("a.bin")) == hashA, "volume unreadable after vetoed removal")
	c.G.Kill(holder)
	time.Sleep(3 * time.Second)

	// Safe removal succeeds even with Explorer showing the drive.
	explorerOn(c, v.Letter, "f6")
	out = ejector(c, "f6")
	if strings.Contains(out, "EJECT_VETOED Device STORAGE\\Volume") {
		// seen once in some twenty runs: WinLUKS had let go (it must have), and Windows' volume
		// device below it refused, as when Explorer looks at the disk just then. A user tries again.
		c.Logf("F6: safe removal vetoed by the volume below:\n%s", out)
		c.ExpectNoneOpen("safe removal vetoed with the volume still open")
		time.Sleep(5 * time.Second)
		out = ejector(c, "f6")
	}
	c.Expect(strings.Contains(out, "EJECT_OK"), "safe removal with Explorer open failed:\n%s", out)
	time.Sleep(3 * time.Second)
	c.ExpectNoneOpen("volume survived safe removal")
	v.Unplug()
	v.HostCheck()

	// Surprise removal with an open handle, then replug and verify data intact.
	v.Plug()
	v.Mount()
	holder, err = c.G.HoldOpen(v.Path("held2.txt"), 10*time.Minute)
	c.Must(err, "holding file open")
	v.Unplug()
	time.Sleep(10 * time.Second)
	c.ExpectNoneOpen("mounted volume not torn down after surprise removal")
	c.G.Kill(holder)

	v.Plug()
	v.Mount()
	c.Expect(c.SHA(v.Path("a.bin")) == hashA, "data damaged after surprise removal and replug")
	v.Unmount()
	v.Unplug()

	testRemovalRacingForcedClose(c, v)
	v.Done()
}

// testRemovalRacingForcedClose pulls the disk out while a forced close is under way and
// programs write: the file system may be unable to dismount then, and must let go of the
// deleted volume all the same (the runner checks that the driver unloads afterwards).
func testRemovalRacingForcedClose(c *harness.Ctx, v *harness.Volume) {
	for round := 0; round < 9; round++ {
		v.Plug()
		v.Mount()
		writer := c.Spawn(fmt.Sprintf("%s fsx %s %d 1000000 8388608 %s", c.Tool("fsx.exe"), v.Path("race.bin"),
			c.Seed+uint64(round), c.Tool("f6_model.bin")), c.Tool("f6_fsx.txt"))
		time.Sleep(4 * time.Second)
		c.Expect(c.G.Alive(writer), "fsx stopped before the removal (round %d): %s", round, fsxVerdict(c.Text(c.Tool("f6_fsx.txt"))))
		closer := 0
		if round%3 != 0 { // every third time the disk goes without a close
			closer = c.Spawn(fmt.Sprintf("%s close %s: --force", c.Tool("winluks.exe"), v.Letter), c.Tool("f6_close.txt"))
			time.Sleep(time.Duration(round) * 100 * time.Millisecond)
		}
		v.Unplug()
		open := true
		for i := 0; i < 20 && open; i++ {
			time.Sleep(time.Second)
			open = !strings.Contains(c.Status(), "no containers are open")
		}
		c.Expect(!open, "round %d: the volume is still open after a forced close and a removal:\n%s", round, c.Status())
		c.G.Kill(writer)
		if closer != 0 {
			c.G.Kill(closer)
		}
	}
}

func explorerClose(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f11", Size: 64 * MiB})

	// Closing from Session 0 while Explorer displays the drive.
	explorerOn(c, v.Letter, "service")
	rc, out := c.Winluks("close "+v.Letter+":", vm.WinluksOpts{})
	c.Expect(rc == 0, "closing from Session 0 with Explorer open failed (rc=%d):\n%s", rc, out)
	held := explorerHandles(c, v.Letter)
	c.Expect(held <= 0, "Explorer still holds %d handle(s) on closed drive", held)

	// Closing from the interactive user desktop.
	v.Mount()
	explorerOn(c, v.Letter, "desktop")
	outFile := c.Tool("f11_close.txt")
	rc, err := c.G.RunInteractive(fmt.Sprintf("%s close %s: > %s 2>&1", c.Tool("winluks.exe"), v.Letter, outFile), true, 5*time.Minute)
	c.Must(err, "closing from desktop")
	c.Expect(rc == 0, "closing from desktop with Explorer open failed (rc=%d):\n%s", rc, c.Text(outFile))
	c.ExpectNoneOpen("volume remained open after desktop close")
	c.PS("Unregister-ScheduledTask -TaskName wlinteractive -Confirm:$false -ErrorAction SilentlyContinue", 0)
}

func pagefile(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f10", Size: 128 * MiB})
	out := c.PS(fmt.Sprintf("& %s pagefile %s 64", c.Tool("fsx.exe"), v.Path("pagefile.sys")), 0).Stdout
	c.Expect(strings.Contains(out, "PAGEFILE_REFUSED"), "paging file allowed on unlocked volume:\n%s", out)
	v.Unmount()
}
