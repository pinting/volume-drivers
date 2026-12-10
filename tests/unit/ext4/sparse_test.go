// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

// Sparse files whose blocks lie further from each other than the volume is large: where a
// block of one is wanted is calculated from the block before it, and may be outside of the
// volume (which once gave blocks of bigalloc volumes a wrong place in their cluster).

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFarWrites(t *testing.T) {
	walker := e4walk(t)
	for _, p := range []struct {
		name string
		args []string
	}{
		{"default", nil},
		{"1k", []string{"-b", "1024"}},
		{"ext3", []string{"-t", "ext3", "-b", "1024"}},
		{"bigalloc", []string{"-O", "bigalloc", "-C", "16384"}},
		{"bigalloc64k", []string{"-O", "bigalloc", "-C", "65536"}},
		{"bigalloc1k", []string{"-b", "1024", "-O", "bigalloc", "-C", "4096"}},
	} {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for seed := int64(0); seed < 6; seed++ {
				img := filepath.Join(dir, "fs.img")
				run(t, "mkfs.ext4", append(append([]string{"-q", "-F"}, p.args...), img, "48M")...)
				r := rand.New(rand.NewSource(seed))
				var sc []string
				const files = 4
				for f := 0; f < files; f++ {
					sc = append(sc, fmt.Sprintf("create f%d 644", f))
				}
				// each block's contents are known, so that blocks that share a place show
				type blk struct{ f, at, seed int }
				written := map[[2]int]int{}
				for i := 0; i < 400; i++ {
					b := blk{r.Intn(files), r.Intn(200000), i + 1} // up to 200 MiB, in KiB
					if r.Intn(3) == 0 {
						b.at = r.Intn(400)
					}
					sc = append(sc, fmt.Sprintf("write f%d %d 1024 %d", b.f, b.at*1024, b.seed))
					written[[2]int{b.f, b.at}] = b.seed
				}
				script := filepath.Join(dir, "script.txt")
				os.WriteFile(script, []byte(strings.Join(sc, "\n")+"\n"), 0o644)
				if out, err := exec.Command(walker, "-w", img, "run", script).CombinedOutput(); err != nil {
					t.Fatalf("seed %d: %v\n%s", seed, err, tail(string(out)))
				}
				fsck(t, img, fmt.Sprintf("seed %d", seed))
				for f := 0; f < files; f++ {
					out, err := exec.Command("debugfs", "-R", fmt.Sprintf("cat f%d", f), img).Output()
					if err != nil {
						t.Fatal(err)
					}
					for k, s := range written {
						for o := k[1] * 1024; k[0] == f && o < (k[1]+1)*1024; o++ {
							if o >= len(out) || out[o] != pat(uint32(s), uint64(o)) {
								t.Fatalf("seed %d: f%d: wrong byte at %d (size %d)", seed, f, o, len(out))
							}
						}
					}
				}
			}
		})
	}
}
