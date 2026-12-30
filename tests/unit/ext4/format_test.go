// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"volume-drivers.test/internal/common/image"
)

// buildFormatter builds e4format, which formats an image using the code of mkext4.
func buildFormatter(t *testing.T) string {
	t.Helper()

	repo, out := getRepoRoot(), filepath.Join(t.TempDir(), "e4format")
	source := filepath.Join(repo, "ext4", "src")

	runCommand(t, "gcc", "-g", "-O1", "-Wall", "-Wextra", "-Wno-unused-parameter", "-Werror", "-fsanitize=address,undefined",
		"-fno-sanitize-recover=undefined", "-I"+source, "-I"+filepath.Join(source, "core"), "-o", out,
		filepath.Join(repo, "tests", "unit", "ext4", "format", "main.c"), filepath.Join(source, "format", "format.c"),
		filepath.Join(source, "core", "crc.c"))

	return out
}

// createOldImage creates a sparse image, the first part of which is full of old data.
func createOldImage(t *testing.T, size, old int64) string {
	t.Helper()

	img := filepath.Join(t.TempDir(), "new.img")

	if err := os.WriteFile(img, bytes.Repeat([]byte{0xFF}, int(old)), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Truncate(img, size); err != nil {
		t.Fatal(err)
	}

	return img
}

// TestFormat creates volumes of many sizes. Linux has to accept them, and both WinExt4 and Linux have to be
// able to write and enlarge them. The size of some leaves only a few blocks for the last group.
func TestFormat(t *testing.T) {
	const mib = 1 << 20

	walker, formatter := buildWalker(t), buildFormatter(t)

	for _, size := range []int64{16 * mib, 17*mib + 4096, 100 * mib, 128 * mib, 128*mib + 4096, 129 * mib, 134 * mib, 512 * mib, 3 << 30, 127 << 30, 5 << 40} {
		for _, option := range []string{"", "ea_inode"} {
			t.Run(fmt.Sprintf("%dMiB%s", size/mib, option), func(t *testing.T) {
				t.Parallel()

				img := createOldImage(t, size, min(size, 140*mib))

				runCommand(t, formatter, img, "Straße", "1893456000", option)
				checkImage(t, img, "formatting")

				header := runCommand(t, "dumpe2fs", "-h", img)

				for _, want := range []string{"Straße", "metadata_csum", "has_journal", option} {
					if !strings.Contains(header, want) {
						t.Errorf("no %q in\n%s", want, header)
					}
				}

				runEntries(t, walker, img, "mkdir dir 755", "create dir/f 644", "write dir/f 0 3000000 1")
				checkImage(t, img, "writing with WinExt4's code")

				if size <= 3<<30 {
					if err := os.Truncate(img, size+200*mib); err != nil {
						t.Fatal(err)
					}

					runCommand(t, "resize2fs", img)
					checkImage(t, img, "enlarging it")
				}
			})
		}
	}
}

// TestFormatInterrupted lets each of the writes fail. The volume must not look like a valid one then,
// neither like the new one nor like what was there before.
func TestFormatInterrupted(t *testing.T) {
	formatter := buildFormatter(t)
	size := int64(140 << 20)

	for _, old := range []string{"ext4", "luks"} {
		t.Run(old, func(t *testing.T) {
			for n := 0; ; n++ {
				img := createOldImage(t, size, 0)

				if old == "ext4" {
					runCommand(t, "mkfs.ext4", "-q", "-F", img)
				} else {
					writeAt(t, img, 0, []byte("LUKS\xba\xbe\x00\x02"))
				}

				_, stderr, code := runWalker(formatter, nil, img, "new", "1893456000", "", strconv.Itoa(n))

				if code == 0 {
					checkImage(t, img, "formatting")

					break
				}

				if code != 1 {
					t.Fatalf("write %d: exit code %d: %s", n, code, stderr)
				}

				if n == 0 {
					continue // nothing was written
				}

				start, err := image.ReadAt(img, 0, 4096)

				if err != nil {
					t.Fatal(err)
				}

				if start[1080] == 0x53 && start[1081] == 0xEF || bytes.HasPrefix(start, []byte("LUKS")) {
					t.Fatalf("after %d writes there's still a valid header", n)
				}

				os.Remove(img)
			}
		})
	}
}
