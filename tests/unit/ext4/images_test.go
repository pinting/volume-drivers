// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

func TestImages(t *testing.T) {
	pt := newProfileTests(t)

	for _, p := range ext4img.ListProfiles() {
		t.Run(p.Name, func(t *testing.T) {
			img := filepath.Join(t.TempDir(), "fs.img")
			got := pt.createImage(t, p, img)
			want := readSourceTree(t, pt.createSource(t, p))

			if adjust := adjustments[p.Name]; adjust != nil {
				adjust(t, img, want)
			}

			// These entries were created by debugfs, and can't be predicted exactly from the source tree.
			for _, special := range []string{"null", "sda", "bigdev"} {
				if w, g := want[special], got[special]; w != nil && g != nil {
					w.Perm, w.UID, w.GID, w.Mtime = g.Perm, g.UID, g.GID, g.Mtime
				}
			}

			compareSource(t, want, got)

			if check := checks[p.Name]; check != nil {
				check(t, pt.walker, img)
			}
		})
	}
}

// TestCorrupted corrupts bytes in the metadata of images and then walks through them. The core is
// allowed to report errors, but mustn't crash or trigger the sanitizers.
func TestCorrupted(t *testing.T) {
	pt := newProfileTests(t)
	source := pt.createSource(t, ext4img.Profile{Source: ext4img.Opts{SmallFiles: 300}})
	rounds := getEnvInt("E4_FUZZ_ROUNDS", 60)

	for _, options := range [][]string{
		nil,
		{"-O", "inline_data"},
		{"-t", "ext2", "-b", "1024"},
		{"-b", "1024", "-O", "^metadata_csum"},
	} {
		img := createImage(t, "64M", append(options, "-d", source)...)

		exec.Command("e2fsck", "-fyD", img).Run()

		content := readFile(t, img)
		random := rand.New(rand.NewSource(int64(len(options))))

		for round := range rounds {
			undo := damage(random, content)
			bad := filepath.Join(t.TempDir(), "bad.img")

			writeFile(t, bad, content)
			undo()

			out, err := exec.Command(pt.walker, bad, "fuzz").CombinedOutput()

			if err != nil {
				kept := filepath.Join(os.TempDir(), fmt.Sprintf("e4fuzz-%d-%d.img", len(options), round))

				os.Rename(bad, kept)
				t.Fatalf("%v round %d (image kept as %s): %v\n%s", options, round, kept, err, getTail(string(out)))
			}

			os.Remove(bad)
		}
	}
}

// damage changes up to 20 bytes, most of them in the first few MiB, which contain the metadata. It
// returns a function that restores the original contents.
func damage(random *rand.Rand, content []byte) func() {
	before := map[int]byte{}

	for range 1 + random.Intn(20) {
		at := random.Intn(4 << 20)

		if random.Intn(3) == 0 {
			at = random.Intn(len(content))
		}

		if _, changed := before[at]; !changed {
			before[at] = content[at]
		}

		content[at] ^= byte(1 + random.Intn(255))
	}

	return func() {
		for at, value := range before {
			content[at] = value
		}
	}
}
