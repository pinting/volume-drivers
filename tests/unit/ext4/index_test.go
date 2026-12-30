// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestDamagedIndex damages the index of a directory, and then adds a name to it. Without checksums the
// name is added without the index. With them that's not possible, so the directory has to stay as it is.
func TestDamagedIndex(t *testing.T) {
	walker := buildWalker(t)

	for _, csum := range []bool{false, true} {
		t.Run(fmt.Sprintf("csum %t", csum), func(t *testing.T) {
			img := filepath.Join(t.TempDir(), "fs.img")
			features := "metadata_csum"

			if !csum {
				features = "^metadata_csum,^uninit_bg,^64bit"
			}

			runCommand(t, "mkfs.ext4", "-q", "-F", "-b", "1024", "-O", features, img, "16M")

			var script strings.Builder

			script.WriteString("mkdir d 755\n")

			for i := range 200 {
				fmt.Fprintf(&script, "create d/some-longer-name-%03d 644\n", i)
			}

			runScript(t, walker, img, script.String()+"commit\n")

			data := readFile(t, img)

			fields := strings.Fields(runCommand(t, "debugfs", "-R", "bmap d 0", img)) // after its version
			block, err := strconv.Atoi(fields[len(fields)-1])

			if err != nil {
				t.Fatal(err)
			}

			// the root of the index has ".", "..", the info with its length of 8, then the limit
			root := block * 1024

			if data[root+8] != '.' || data[root+29] != 8 || data[root+32] < 100 {
				t.Fatal("there's no index")
			}

			data[root+32]--
			writeFile(t, img, data)

			file := img + ".script"

			writeFile(t, file, []byte("create d/new 644\ncommit\n"))

			out, err := exec.Command(walker, "-v", "-w", img, "run", file).CombinedOutput()

			if !csum {
				if err != nil {
					t.Fatalf("adding a name: %v\n%s", err, getTail(string(out)))
				}

				runScript(t, walker, img, "unlink d/new\nunlink d/some-longer-name-117\ncommit\n")

				return
			}

			if !strings.Contains(string(out), "corruption: directory index") {
				t.Errorf("the damage wasn't reported:\n%s", getTail(string(out)))
			}

			if !bytes.Equal(readFile(t, img)[root:root+1024], data[root:root+1024]) {
				t.Error("the index has been changed")
			}
		})
	}
}
