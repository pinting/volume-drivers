// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"os"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/targets/luks"
)

const (
	trimEpochs     = 4
	trimIOs        = 100
	trimMaxSectors = 64
	trimsPerEpoch  = 40
)

func checkTrimRefused(c *harness.Ctx, seed uint64) {
	container := c.CreatePatternContainer("l9t", luks.Default(), readOnlyPayload, seed)
	count, _ := runTrims(c, container, seed, false)

	c.Expect(count == 0, "the volume passed %d TRIM requests down although discards weren't allowed", count)
	c.DoneWith(container.Path)
}

// checkTrimAllowed: the disk deallocates exactly the trimmed ranges, which the host model then treats as undefined.
func checkTrimAllowed(c *harness.Ctx, seed uint64) {
	container := c.CreatePatternContainer("l9t", luks.Default(), readOnlyPayload, seed)
	count, mapText := runTrims(c, container, seed, true)

	c.Expect(count > 0, "TRIM was allowed but the volume passed none down")

	// the trimmed ranges are zeroes in the image (QEMU deallocates), so they can't decrypt
	// to the model: CheckAfterCrash skips them; everything else must be intact
	decrypted := c.Decrypt(container)

	defer os.Remove(decrypted)

	schedule := pattern.NewSchedule(seed, readOnlyPayload, 4096, trimIOs, trimMaxSectors, trimsPerEpoch)
	problems, err := schedule.CheckAfterCrash(decrypted, trimEpochs, 0)

	c.Must(err, "checking")
	c.Expect(len(problems) == 0, "data next to trimmed ranges damaged: %v", cut(problems))

	generations, err := pattern.ParseGenMap(mapText)

	c.Must(err, "reading the map")
	checkDeallocated(c, container, generations)
	c.DoneWith(container.Path)
}

// runTrims sends TRIM through blktest (raw DSM requests) to a volume on an NVMe disk (Windows doesn't TRIM USB
// bulk-only ones). It returns how many the volume passed down, and blktest's map of what each unit holds now.
func runTrims(c *harness.Ctx, container *luks.Container, seed uint64, allow bool) (int, string) {
	c.ProtectHeader(container)

	args := ""

	if allow {
		args = "--allow-discards"
	}

	volume := openWhole(c, "l9t", container, harness.DiskOpts{NVMe: true}, args)
	status := c.ReadStatus()

	c.Expect(strings.Contains(status, "discards") == allow, "status: discards should be %v:\n%s", allow, status)
	c.Expect(!strings.Contains(status, "no-TRIM-on-disk"), "the NVMe test disk doesn't offer TRIM:\n%s", status)

	mapFile := c.Tool("l9_map.txt")

	mustRunBlktest(c, fmt.Sprintf("TRIM allowed=%v", allow), guesttools.BlkRun{
		Device:     volume.device,
		Seed:       seed,
		Epochs:     trimEpochs,
		IOs:        trimIOs,
		Threads:    4,
		MaxSectors: trimMaxSectors,
		Trims:      trimsPerEpoch,
		MapOut:     mapFile,
		Flags:      guesttools.DefaultVerify,
	})

	// a TRIM that doesn't waive zeros on later reads is refused: decrypted, trimmed sectors
	// are garbage, whatever the disk below does
	out := runBlktest(c, fmt.Sprintf("trim %s 0 1048576 0", volume.device), 0)

	c.Expect(strings.Contains(out, "TRIM_FAILED"), "a TRIM asking for zeros afterwards wasn't refused: %s", out)

	count := luks.ParseTrimCount(c.ReadStatus())
	mapText := c.ReadText(mapFile)

	volume.close(c)
	c.Detach("l9t")
	c.Logf("TRIM allowed=%v: the volume passed %d TRIM requests down", allow, count)

	return count, mapText
}

// checkDeallocated: each trimmed 4 KiB block must be zeroes in the ciphertext image, or the TRIM didn't reach the right
// place. (QEMU may leave some allocated.)
func checkDeallocated(c *harness.Ctx, container *luks.Container, generations []uint64) {
	const units = 4096 / pattern.UnitSize

	trimmed, zero := 0, 0

	for unit := 0; unit < len(generations); unit += units {
		if generations[unit] != pattern.Trimmed {
			continue
		}

		trimmed++
		block, err := image.ReadAt(container.Path, container.DataOffset+int64(unit)*pattern.UnitSize, 4096)

		c.Must(err, "reading the image")

		if image.IsZero(block) {
			zero++
		}
	}

	c.Logf("trimmed 4 KiB blocks: %d, deallocated in the image: %d", trimmed, zero)
	c.Expect(trimmed > 0 && zero*2 >= trimmed, "trimmed blocks weren't deallocated on the disk (%d of %d)", zero, trimmed)
}
