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
			got := pt.image(t, p, img)
			want := expect(t, pt.source(t, p))

			if adjust := adjusts[p.Name]; adjust != nil {
				adjust(t, img, want)
			}

			// entries the source can't predict exactly (made by debugfs)
			for _, special := range []string{"null", "sda", "bigdev"} {
				if w, g := want[special], got[special]; w != nil && g != nil {
					w.Perm, w.UID, w.GID, w.Mtime = g.Perm, g.UID, g.GID, g.Mtime
				}
			}

			compare(t, want, got)

			if check := checks[p.Name]; check != nil {
				check(t, pt.walker, img)
			}
		})
	}
}

// TestCorrupted flips bytes in the metadata of images and walks them: the core may
// report errors but must not crash or trip the sanitizers.
func TestCorrupted(t *testing.T) {
	pt := newProfileTests(t)
	walker, src := pt.walker, pt.source(t, ext4img.Profile{Source: ext4img.Opts{SmallFiles: 300}})
	rounds := envInt("E4_FUZZ_ROUNDS", 60)

	for _, mk := range [][]string{nil, {"-O", "inline_data"}, {"-t", "ext2", "-b", "1024"}, {"-b", "1024", "-O", "^metadata_csum"}} {
		img := filepath.Join(t.TempDir(), "base.img")
		args := append([]string{"-F", "-q"}, mk...)

		run(t, "mkfs.ext4", append(args, "-d", src, img, "64M")...)
		exec.Command("e2fsck", "-fyD", img).Run()

		base := read(t, img)
		// metadata lives in the first few MiB and around the group starts; corrupt there
		r := rand.New(rand.NewSource(int64(len(mk))))

		for i := 0; i < rounds; i++ {
			undo := map[int]byte{}

			for k := 0; k < 1+r.Intn(20); k++ {
				off := r.Intn(4 << 20)

				if r.Intn(3) == 0 {
					off = r.Intn(len(base))
				}

				if _, ok := undo[off]; !ok {
					undo[off] = base[off]
				}

				base[off] ^= byte(1 + r.Intn(255))
			}

			bad := filepath.Join(t.TempDir(), "bad.img")

			write(t, bad, base)

			for off, b := range undo {
				base[off] = b
			}

			cmd := exec.Command(walker, bad, "fuzz")
			out, err := cmd.CombinedOutput()

			if err != nil {
				keep := filepath.Join(os.TempDir(), fmt.Sprintf("e4fuzz-%d-%d.img", len(mk), i))

				os.Rename(bad, keep)
				t.Fatalf("%v round %d (image kept as %s): %v\n%s", mk, i, keep, err, tail(string(out)))
			}

			os.Remove(bad)
		}
	}
}
