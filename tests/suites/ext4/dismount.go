// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
)

func init() {
	register(harness.Test{
		ID:    "E17",
		Name:  "ext4-dismount",
		Run:   testDismount,
		Title: "dismount: files deleted while open are freed and the volume left clean; a locked volume that was written to directly keeps every byte",
	})
}

func testDismount(c *harness.Ctx) {
	for _, opt := range []string{"orphan_file", "^orphan_file"} {
		testDismountWithOpenUnlinkedFile(c, opt)
	}
	for _, how := range []string{"dismount", "close"} {
		testRawWriteToLockedVolume(c, how)
	}
}

// A deleted file is still open when the volume is dismounted: its blocks are free and the
// volume clean afterwards, and the program that has it open only gets errors.
func testDismountWithOpenUnlinkedFile(c *harness.Ctx, opt string) {
	what := "E17 " + opt
	part := mkfsExt4(c, "e17", "", 64, "-O", opt)
	disk, _, letter := attachSingleExt4(c, "e17", part, harness.DiskOpts{}, what)
	defer os.Remove(disk)

	outFile := c.Tool("e17_hold.txt")
	c.PS("Remove-Item "+outFile+" -ErrorAction SilentlyContinue", time.Minute)
	holder := c.Spawn(fmt.Sprintf(`%s holdunlink %s:\unlinked.bin`, c.Tool("e4test.exe"), letter), outFile)
	ready := false
	for i := 0; i < 30 && !ready; i++ {
		ready = strings.Contains(c.Text(outFile), "HOLD_READY")
		time.Sleep(time.Second)
	}
	c.Expect(ready, "%s: holdunlink did not reach HOLD_READY:\n%s", what, c.Text(outFile))

	out := c.PS(fmt.Sprintf(`fsutil volume dismount %s: 2>&1 | Out-String; "RC=$LASTEXITCODE"`, letter), time.Minute).Stdout
	c.Expect(strings.Contains(out, "RC=0"), "%s: fsutil volume dismount: %s", what, out)
	// the disk goes before anything mounts the volume again and tidies up
	c.Detach("e17")
	c.G.WaitDiskGone(vm.SerialOf("e17"), time.Minute)
	c.G.Kill(holder)
	time.Sleep(2 * time.Second)
	verifyAllClean(c, disk, what, false)
}

// testRawWriteToLockedVolume: what a formatter writes isn't overwritten by the file system
// when the volume is dismounted or unlocked.
func testRawWriteToLockedVolume(c *harness.Ctx, how string) {
	what := "E17 raw write, " + how
	part := mkfsExt4(c, "e17raw", "", 64)
	disk, _, letter := attachSingleExt4(c, "e17raw", part, harness.DiskOpts{}, what)
	defer os.Remove(disk)

	// changes for the file system to write back
	c.PS(fmt.Sprintf(`1..200 | %% { [IO.File]::WriteAllText("%s:\f$_.txt", "x" * 5000) }`, letter), time.Minute)
	out := runE4Test(c, fmt.Sprintf(`rawwrite %s: %s`, letter, how), 2*time.Minute)
	c.Expect(strings.Contains(out, "RAW_OK"), "%s: %s", what, out)
	c.Detach("e17raw")
	c.G.WaitDiskGone(vm.SerialOf("e17raw"), time.Minute)
	time.Sleep(2 * time.Second)

	f, err := os.Open(disk)
	c.Must(err, "opening %s", disk)
	defer f.Close()
	mbr := make([]byte, 512)
	_, err = f.ReadAt(mbr, 0)
	c.Must(err, "reading %s", disk)
	got := make([]byte, 1<<20)
	_, err = f.ReadAt(got, int64(binary.LittleEndian.Uint32(mbr[0x1be+8:]))*512)
	c.Must(err, "reading %s", disk)
	if i := bytes.IndexFunc(got, func(r rune) bool { return r != 0x5a }); i >= 0 {
		c.Expect(false, "%s: byte %d of the volume was overwritten", what, i)
	}
}
