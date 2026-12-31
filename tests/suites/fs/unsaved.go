// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:     "F52",
		Name:   "unsaved-data",
		Run:    testUnsavedData,
		SkipOn: skipWindowsFileSystems,
		Title: "a file has been written and closed, but the disk doesn't accept its data: locking the volume, or closing the " +
			"container, says so instead of going on as if everything was saved; the next attempt works; and the file doesn't " +
			"replace another one",
	})
}

func skipWindowsFileSystems(fileSystem string, _ bool) string {
	if fileSystem == "ntfs" || fileSystem == "exfat" {
		return "it's up to Windows what its own file systems do"
	}

	return ""
}

//go:embed unsaved.ps1
var unsavedScript string

const errAccessDenied = "LOCK 5" // somebody has a file open

func testUnsavedData(c *harness.Ctx) {
	const size = 512 * MiB

	v := c.NewVolume(harness.VolumeSpec{ID: "f52", Size: size, NVMe: true})
	before, after := pattern.Bytes(c.Seed, 1, MiB), pattern.Bytes(c.Seed, 2, MiB)
	other := pattern.Bytes(c.Seed, 3, 300000)

	c.MustRunPS(fmt.Sprintf(`[void][IO.Directory]::CreateDirectory('%s')`, v.Path("place")), time.Minute)

	if c.FS.Name() == "btrfs" {
		// so that the file is overwritten in place, as it is with ext4
		rc, out := c.Run(c.Tool("btrtest.exe")+" nocow "+v.Path("place"), time.Minute)

		c.Expect(rc == 0, "F52: btrtest nocow: exit code %d:\n%s", rc, out)
	}

	for name, data := range map[string][]byte{"before.bin": before, "after.bin": after} {
		local := c.Path(name)

		c.Must(os.WriteFile(local, data, 0o644), "writing %s", name)
		c.Push(local)
	}

	c.MustRunPS(fmt.Sprintf(`Copy-Item '%s' '%s'`, c.Tool("before.bin"), v.Path("place/data.bin")), time.Minute)
	copyFiles(c, v, image.Files{"other.bin": other})
	v.Eject()

	// If it's encrypted we can't tell where the file is, so the disk doesn't accept anything.
	ranges := []nbdcache.Range{{Start: 0, End: 2 * size}}

	if !v.Encrypted() {
		ranges = nil

		for i, at := range findPages(c, v.Image, before) {
			c.Expect(at >= 0, "F52: page %d of the file isn't on the disk", i)

			ranges = append(ranges, nbdcache.Range{Start: at, End: at + page})
		}
	}

	v.Cache = c.CacheDisk("f52", v.Image, page)
	v.Insert()
	v.Cache.FailWrites(ranges...)

	run := func(write int, target string) string {
		script := fmt.Sprintf("& {\n%s\n} '%s' '%s' '%s' %d '%s' 2>&1 | Out-String -Width 300", unsavedScript,
			v.Path("place/data.bin"), c.Tool("after.bin"), v.Letter, write, target)

		return strings.TrimSpace(c.RunPS(script, 5*time.Minute).Stdout)
	}
	lock := func(write int) string { return run(write, "") }

	// The lazy writer could be faster, in which case Windows reports it. So try this a few times. If the volume
	// has become read-only, the file can't be written again.
	told := ""

	for i := 0; i < 5 && told == ""; i++ {
		out := lock(1)

		c.Logf("F52: %s, %d writes failed", strings.Join(strings.Fields(out), " "), v.Cache.Stats().FailedWrites)

		if strings.HasPrefix(out, "LOCK ") && out != "LOCK 0" && out != errAccessDenied {
			told = out
		}
	}

	c.Expect(told != "", "F52: the volume could be locked, and nobody was told that a file on it isn't saved")

	// It mustn't stay like this forever, as otherwise nobody could remove or format the disk.
	again := ""

	for i := 0; i < 20 && again != "LOCK 0"; i++ {
		if i > 0 {
			time.Sleep(500 * time.Millisecond)
		}

		again = lock(0)
	}

	c.Expect(again == "LOCK 0", "F52: the volume can't be locked any more: %s", again)

	if v.Encrypted() {
		checkRefusedClose(c, v, ranges)

		return
	}

	// a program that saves a file by replacing the old one has to keep the old one
	out := run(1, v.Path("other.bin"))

	c.Logf("F52: %s, %d writes failed", strings.Join(strings.Fields(out), " "), v.Cache.Stats().FailedWrites)
	c.Expect(strings.HasPrefix(out, "REPLACE ") && out != "REPLACE 0", "F52: a file that isn't saved has replaced a good one: %s", out)

	// once the disk works again, everything has to be fine
	v.Cache.FailWrites()

	out = lock(1)

	c.Logf("F52: after the disk works again: %s", out)
	v.Eject()
	v.Cache.Stop()
	v.Cache = nil
	v.Insert()
	checkFiles(c, v, image.Files{"other.bin": other, "place/data.bin": after}, "after the disk worked again")
	v.Eject()
	v.LastCheck()
}

// checkRefusedClose does the same with winluks close. This needs a new disk, as the failed commit has made the
// volume read-only.
func checkRefusedClose(c *harness.Ctx, v *harness.Volume, ranges []nbdcache.Range) {
	v.UnplugDead()
	v.Cache.Stop()
	v.Cache = c.CacheDisk("f52", v.Image, page)
	v.Insert()
	v.Cache.FailWrites(ranges...)

	out := c.RunPS(fmt.Sprintf(`
$to = '%s'
$data = [IO.File]::ReadAllBytes('%s')
$f = [IO.File]::Open($to, 'Open', 'Write', 'ReadWrite')
$f.Write($data, 0, $data.Length)
$f.Dispose()
$out = cmd /c "C:\opt\volume-drivers\winluks\bin\winluks.exe close %s: 2>&1" | Out-String
"CLOSE $LASTEXITCODE $out"`, v.Path("place/data.bin"), c.Tool("after.bin"), v.Letter), 5*time.Minute).Stdout

	out = strings.Join(strings.Fields(out), " ")

	c.Logf("F52: %s, %d writes failed", out, v.Cache.Stats().FailedWrites)
	c.Expect(strings.HasPrefix(out, "CLOSE 5 ") && strings.Contains(out, "couldn't be written"),
		"F52: the container was closed as if everything was saved: %s", out)

	v.UnplugDead()
	v.Cache.Stop()
	v.Cache = nil
	v.Insert()
	v.Eject()
	v.LastCheck()
}
