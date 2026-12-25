// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestTruncateToSameSize: blocks that were allocated past a file's end (for data that's still in the cache, say) go
// when the file is cut to the size that it has, as on Linux.
func TestTruncateToSameSize(t *testing.T) {
	walker := e4walk(t)
	img := filepath.Join(t.TempDir(), "fs.img")

	run(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-I", "256", "-O", "^inline_data", img, "32M")
	runScript(t, walker, img, "create empty 644\nfalloc empty 0 3000000 1\n"+
		"create short 644\nwrite short 0 5000 7\nfalloc short 0 3000000 1\n"+
		"create kept 644\nfalloc kept 0 1048576 1\ncommit\n"+
		"trunc empty 0\ntrunc short 5000\n")

	fsck(t, img, "after cutting files to their size")

	for _, f := range []struct{ name, size, sectors string }{{"empty", "0", "0"}, {"short", "5000", "16"}, {"kept", "0", "2048"}} {
		out := run(t, "debugfs", "-R", "stat /"+f.name, img)
		size, blocks := regexp.MustCompile(`Size: (\d+)`).FindStringSubmatch(out), regexp.MustCompile(`Blockcount: (\d+)`).FindStringSubmatch(out)

		if size == nil || blocks == nil || size[1] != f.size || blocks[1] != f.sectors {
			t.Errorf("%s: size and sectors %v %v, expected %s and %s", f.name, size, blocks, f.size, f.sectors)
		}
	}
}

// TestBlockMapZeros: a file with a block map that was made longer gets its blocks, as zeros, for a mapping that is
// written through; past its end it gets none.
func TestBlockMapZeros(t *testing.T) {
	walker := e4walk(t)
	img := filepath.Join(t.TempDir(), "fs.img")

	run(t, "mkfs.ext4", "-q", "-F", "-t", "ext3", "-b", "1024", img, "32M")
	runScript(t, walker, img, "create f 644\nwrite f 0 5000 7\ntrunc f 3000000\nfalloc f 5000 2995000 9\n")

	if out := runScript(t, walker, img, "try falloc f 0 3100000 9\n"); !strings.Contains(out, "UNSUPP") {
		t.Errorf("blocks past the end of a block-mapped file:\n%s", out)
	}

	fsck(t, img, "with the zeros")

	want := make([]byte, 3000000)

	for i := range want[:5000] {
		want[i] = pat(7, uint64(i))
	}

	if got := walkImage(t, walker, 512, img)["f"]; got == nil || got.Content != crcOf(want) {
		t.Errorf("the file reads wrong: %+v", got)
	}

	if out := run(t, "debugfs", "-R", "stat /f", img); !regexp.MustCompile(`Blockcount: 5\d{3}\b|Blockcount: 6\d{3}\b`).MatchString(out) {
		t.Errorf("the file has holes:\n%s", out)
	}
}

// TestEmptyPointerBlocks: on a full volume, a block map gets a block for its pointers (they may use what is held back)
// and then none for the data. The pointer block has to go again, at once or, where it was left behind, with the file:
// without a pointer in it, it looks like a hole.
func TestEmptyPointerBlocks(t *testing.T) {
	walker := e4walk(t)

	for _, bs := range []int{1024, 4096} {
		t.Run(fmt.Sprint(bs), func(t *testing.T) {
			img := filepath.Join(t.TempDir(), "fs.img")

			run(t, "mkfs.ext4", "-q", "-F", "-t", "ext3", "-b", fmt.Sprint(bs), "-m", "0", img, "32M")

			sc := []string{"create a 644", "create b 644", "create fill 644", "trunc a 20000000", "trunc b 20000000"}
			at := 0

			for n := 4 << 20; n >= bs; n /= 2 {
				for k := 0; k < 8; k++ {
					sc = append(sc, fmt.Sprintf("try write fill %d %d 1", at, n))
					at += n
				}
			}

			for i := 0; i < 40; i++ {
				sc = append(sc, fmt.Sprintf("try write a %d %d 5", 12*bs+i*400000, bs))
			}

			out := runEntries(t, walker, img, append(sc, "commit")...)

			if !strings.Contains(out, "NOSPC") {
				t.Fatalf("the volume didn't get full:\n%s", tail(out))
			}

			fsck(t, img, "with the volume full")

			if out := run(t, "debugfs", "-R", "stat /a", img); !strings.Contains(out, "Blockcount: 0") {
				t.Errorf("refused writes left blocks behind:\n%s", out)
			}

			// what an older driver left: an empty indirect block, and one in the double indirect block
			runScript(t, walker, img, "unlink fill\nunlink a\ncommit\n")

			free := strings.Fields(run(t, "debugfs", "-R", "ffb 3", img))
			b := free[len(free)-3:]
			f, err := os.OpenFile(img, os.O_RDWR, 0)

			if err != nil {
				t.Fatal(err)
			}

			for i := range b {
				block := make([]byte, bs)

				if i == 1 {
					n, _ := strconv.ParseUint(b[2], 10, 32)

					binary.LittleEndian.PutUint32(block[8:], uint32(n))
				}

				at, _ := strconv.ParseInt(b[i], 10, 64)

				if _, err := f.WriteAt(block, at*int64(bs)); err != nil {
					t.Fatal(err)
				}
			}

			f.Close()
			run(t, "debugfs", "-w", "-R", "sif /b block[IND] "+b[0], img)
			run(t, "debugfs", "-w", "-R", "sif /b block[DIND] "+b[1], img)
			exec.Command("e2fsck", "-fy", img).Run() // (the bitmap and the counts)
			fsck(t, img, "with empty pointer blocks")

			if out := run(t, "debugfs", "-R", "stat /b", img); !strings.Contains(out, fmt.Sprintf("Blockcount: %d\n", 3*bs/512)) {
				t.Fatalf("the file didn't get its empty pointer blocks:\n%s", out)
			}

			runScript(t, walker, img, "unlink b\n")
			fsck(t, img, "after deleting the file with them")
		})
	}
}
