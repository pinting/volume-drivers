// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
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
		ID:     "F50",
		Name:   "recovered-writes",
		Run:    testRecoveredWrites,
		SkipOn: skipWindowsOwn,
		Title: "a disk refuses writes for a while: forcing a file to the disk fails, and once the disk works again, " +
			"writing it again either fails as well or everything is on the disk",
	})
}

// This writes the file and forces it to the disk. Forcing it once more without writing isn't enough
// after a failure, as Windows drops what it couldn't write. It does so with every file system.
const recoveredScript = `
$f = [IO.File]::Open('%s', 'Open', 'Write', 'ReadWrite')
$watch = [Diagnostics.Stopwatch]::StartNew()
$result = 'fine'
try {
	$b = [IO.File]::ReadAllBytes('%s')
	$f.Write($b, 0, $b.Length)
	$f.Flush($true)
} catch { $result = $_.Exception.GetBaseException().GetType().Name }
try { $f.Dispose() } catch { }
"$result after $($watch.ElapsedMilliseconds) ms"`

// windowsForgets returns whether Windows might not write a page to a disk that has just refused writes.
// Windows' cache manager can forget to mark the first page of a 256 KiB view dirty after a failed flush
// unless the file system purges the failed range. Our own drivers avoid this, while Windows' own drivers
// still hit it under Driver Verifier.
func windowsForgets(c *harness.Ctx) bool {
	return len(c.Profile.Verify) > 0 && (c.FS.Name() == "ntfs" || c.FS.Name() == "exfat")
}

func testRecoveredWrites(c *harness.Ctx) {
	const size = 512 * MiB

	v := c.NewVolume(harness.VolumeSpec{ID: "f50", Size: size, NVMe: true})
	worked := 0

	for i := range 6 {
		name := fmt.Sprintf("data%d.bin", i)
		data := pattern.Bytes(c.Seed, uint64(100+i), []int{16 * MiB, 3 * MiB, 40 * MiB}[i%3])
		local := c.Path(name)

		c.Must(os.WriteFile(local, data, 0o644), "writing %s", name)
		c.Push(local)

		copyFiles(c, v, image.Files{name: make([]byte, len(data))})

		// each time with a new disk, as a failed commit makes the volume read-only
		v.Eject()
		v.Cache = c.CacheDisk("f50", v.Image, 4096)
		v.Insert()

		v.Cache.FailWrites(nbdcache.Range{Start: 0, End: 2 * size})
		first := strings.TrimSpace(c.RunPS(fmt.Sprintf(recoveredScript, v.Path(name), c.Tool(name)), 5*time.Minute).Stdout)

		v.Cache.FailWrites()
		second := strings.TrimSpace(c.RunPS(fmt.Sprintf(recoveredScript, v.Path(name), c.Tool(name)), 5*time.Minute).Stdout)

		c.Logf("F50: %d MiB: %s, then %s", len(data)/MiB, first, second)
		c.Expect(!strings.HasPrefix(first, "fine"), "F50: forcing the data to a disk that refuses it worked")

		if strings.HasPrefix(second, "fine") {
			// what Windows has in its cache doesn't count
			v.Cache.Crash(c.Seed+uint64(i), 0)
			v.UnplugDead()
			v.Cache.Stop()
			v.Cache = nil
			v.Insert()

			if !windowsForgets(c) {
				checkFiles(c, v, image.Files{name: data}, "after the disk worked again")
			}

			worked++
		} else {
			v.UnplugDead()
			v.Cache.Stop()
			v.Cache = nil
			v.Insert()
		}
	}

	c.Logf("F50: the second attempt worked %d of 6 times", worked)
	v.Eject()
	v.LastCheck()
}
