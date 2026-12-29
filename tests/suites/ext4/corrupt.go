// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"math/rand/v2"
	"os"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:    "E11",
		Name:  "ext4-corrupt",
		Run:   testCorruptImages,
		Title: "corruption: randomly damaged images mount or are refused, walking them returns per-file errors with no bugcheck and nothing written",
	})
}

func testCorruptImages(c *harness.Ctx) {
	const perDisk = 8

	c.ExpectDriverCorruption = true

	random := rand.New(rand.NewPCG(c.Seed, 11))
	source := prepareSource(c, ext4img.Opts{SmallFiles: 300}, "corrupt")
	whole := []partition{
		makePartition(c, "e11a", source, 64),
		makePartition(c, "e11b", source, 64, "-O", "inline_data"),
		makePartition(c, "e11c", source, 64, "-t", "ext2", "-b", "1024"),
		makePartition(c, "e11d", source, 64, "-b", "1024", "-O", "^metadata_csum"),
	}

	mounted := 0

	for round := range harness.GetEnvInt("E4_GUEST_FUZZ_ROUNDS", 3) {
		var damaged []partition

		for i := range perDisk {
			damaged = append(damaged, damage(c, random, whole[(round*perDisk+i)%len(whole)], i))
		}

		mounted += walkDamaged(c, fmt.Sprintf("e11r%d", round), damaged)
	}

	c.Expect(mounted > 0, "E11: not one of the damaged images was mounted")

	for _, part := range whole {
		os.Remove(part.image)
	}
}

// damage returns a copy of a partition with some bytes changed, most of them in areas containing
// metadata.
func damage(c *harness.Ctx, random *rand.Rand, whole partition, number int) partition {
	content, err := os.ReadFile(whole.image)

	c.Must(err, "reading base image %s", whole.image)

	for range 1 + random.IntN(20) {
		at := random.IntN(4 << 20)

		if random.IntN(3) == 0 {
			at = random.IntN(len(content))
		}

		content[at] ^= byte(1 + random.IntN(255))
	}

	damaged := partition{name: whole.name, image: c.Path(fmt.Sprintf("e11_%d.img", number)), size: whole.size}

	c.Must(os.WriteFile(damaged.image, content, 0o644), "writing damaged image %s", damaged.image)

	return damaged
}

// walkDamaged reads everything on the partitions that Windows was able to mount, and returns how
// many this was.
func walkDamaged(c *harness.Ctx, id string, damaged []partition) int {
	disk := wrapGPT(c, id, damaged)

	for _, part := range damaged {
		os.Remove(part.image)
	}

	hash := hashImage(c, disk)
	mounted := waitSettled(c, c.Attach(id, disk, harness.DiskOpts{ReadOnly: true}))

	c.Logf("E11 %s: %d of %d damaged images mounted", id, len(mounted), len(damaged))

	for _, volume := range mounted {
		if letter := volume.Letter(); letter != "" {
			// I/O errors for files are fine, but hangs and bugchecks aren't.
			c.RunPS(fmt.Sprintf(`cmd /c "%s walk %s:\ > NUL 2> NUL"`, c.Tool("e4diag.exe"), letter), 20*time.Minute)
		}
	}

	c.Detach(id)
	checkUnchanged(c, disk, hash, "E11 corrupted images")
	c.DoneWith(disk)

	return len(mounted)
}
