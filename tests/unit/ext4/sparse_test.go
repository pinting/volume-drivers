// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

// Sparse files whose blocks lie further from each other than the volume is large: where a
// block of one is wanted is calculated from the block before it, and may be outside of the
// volume (which once gave blocks of bigalloc volumes a wrong place in their cluster).

import (
	"bufio"
	"fmt"
	"io"
	"maps"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
					blocks := map[int]int{}

					for k, s := range written {
						if k[0] == f {
							blocks[k[1]] = s
						}
					}

					if err := checkBlocks(img, fmt.Sprintf("f%d", f), blocks); err != nil {
						t.Fatalf("seed %d: f%d: %v", seed, f, err)
					}
				}
			}
		})
	}
}

// checkBlocks has debugfs read a file, and compares the KiB that were written (place: seed). The file is of
// up to 200 MiB, so it's read as it comes, not into memory.
func checkBlocks(img, name string, blocks map[int]int) error {
	cmd := exec.Command("debugfs", "-R", "cat "+name, img)
	out, err := cmd.StdoutPipe()

	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	defer cmd.Wait()
	defer out.Close() // (first, so that debugfs ends)

	in := bufio.NewReaderSize(out, 1<<20)
	buf := make([]byte, 1024)
	at := 0 // in KiB

	for _, k := range slices.Sorted(maps.Keys(blocks)) {
		if _, err := io.CopyN(io.Discard, in, int64(k-at)*1024); err != nil {
			return fmt.Errorf("it ends before %d: %v", k*1024, err)
		}

		if _, err := io.ReadFull(in, buf); err != nil {
			return fmt.Errorf("it ends in the KiB at %d: %v", k*1024, err)
		}

		for i, b := range buf {
			if o := k*1024 + i; b != pat(uint32(blocks[k]), uint64(o)) {
				return fmt.Errorf("wrong byte at %d", o)
			}
		}

		at = k + 1
	}

	return nil
}
