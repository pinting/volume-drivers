// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:    "B4",
		Name:  "btrfs-features",
		Run:   testFeatures,
		Title: "what Btrfs is used for: subvolumes, snapshots (writable and read-only), reflinks, compression, balance and scrub from Windows",
	})
}

// featuresTest is the volume used by B4, along with what should be on it.
type featuresTest struct {
	c     *harness.Ctx
	v     *harness.Volume
	files image.Files // files created by Linux
	want  image.Tree
}

func testFeatures(c *harness.Ctx) {
	files := image.Files{
		"big.bin":  pattern.Bytes(c.Seed, 7100, 5*mib+123),
		"text.txt": bytes.Repeat([]byte("the same line again and again, which compresses well\n"), 40000),
	}

	f := &featuresTest{
		c:     c,
		v:     c.NewVolume(harness.VolumeSpec{ID: "b4", Size: 700 * mib, HostFiles: files}),
		files: files,
		want:  files.Hash(),
	}

	f.checkSnapshots()
	f.checkClone()
	f.checkCompression()
	f.deleteSnapshot()
	runTool(c, "balance", f.v.Letter)
	checkClean(c, f.v.Letter, "in the end")
	verifyVolume(c, f.v, f.want, "B4")
}

// mustRunPS runs a script in which {{l}} is replaced by the volume's drive letter.
func (f *featuresTest) mustRunPS(script string) string {
	return f.c.MustRunPS(renderPS(script, f.v.Letter), 5*time.Minute)
}

// runTool runs btrtest.exe, also replacing {{l}} in its arguments.
func (f *featuresTest) runTool(command, args string) string {
	return runTool(f.c, command, renderPS(args, f.v.Letter))
}

const changeSnapshotsScript = `
[IO.File]::WriteAllText('{{l}}:\work\a.bin', 'changed')
Remove-Item {{l}}:\work\b.txt
[IO.File]::WriteAllText('{{l}}:\snap\c.txt', 'in the snapshot')
try { [IO.File]::WriteAllText('{{l}}:\frozen\c.txt', 'x'); 'WROTE' } catch { 'REFUSED' }
try { [IO.File]::Delete('{{l}}:\frozen\b.txt'); 'DELETED' } catch { 'REFUSED' }`

// checkSnapshots creates a subvolume, with a writable and a read-only snapshot of it, and checks
// that each keeps its own files.
func (f *featuresTest) checkSnapshots() {
	f.runTool("subvol", `{{l}}:\ work`)
	f.mustRunPS(`Copy-Item {{l}}:\big.bin {{l}}:\work\a.bin; Copy-Item {{l}}:\text.txt {{l}}:\work\b.txt`)
	f.runTool("snapshot", `{{l}}:\work {{l}}:\ snap`)
	f.runTool("snapshot", `{{l}}:\work {{l}}:\ frozen ro`)

	out := f.mustRunPS(changeSnapshotsScript)

	f.c.Expect(strings.Count(out, "REFUSED") == 2, "B4: the read-only snapshot took changes: %s", out)

	f.want["work/a.bin"] = image.HashBytes([]byte("changed"))
	f.want["snap/a.bin"] = f.want["big.bin"]
	f.want["snap/b.txt"] = f.want["text.txt"]
	f.want["snap/c.txt"] = image.HashBytes([]byte("in the snapshot"))
	f.want["frozen/a.bin"] = f.want["big.bin"]
	f.want["frozen/b.txt"] = f.want["text.txt"]
}

// checkClone checks that changing a clone doesn't change the original file.
func (f *featuresTest) checkClone() {
	f.runTool("reflink", `{{l}}:\big.bin {{l}}:\clone.bin`)
	f.c.Expect(f.c.HashFile(f.v.Path("clone.bin")) == f.want["big.bin"], "B4: the clone differs")
	f.mustRunPS(`$f = [IO.File]::OpenWrite('{{l}}:\clone.bin')
$f.Position = 1000000
$f.Write((New-Object byte[] 500000), 0, 500000)
$f.Close()`)

	clone := bytes.Clone(f.files["big.bin"])

	clear(clone[1000000:1500000])

	f.want["clone.bin"] = image.HashBytes(clone)

	// the original goes on after the clone's end, which mustn't show up when the clone is extended
	out := f.runTool("clonetail", `{{l}}:\big.bin {{l}}:\tail.bin`)
	f.c.Expect(strings.Contains(out, "whole=0 last=0"), "B4: the clone has data of the original behind its end: %s", out)

	// the second clone replaced the first, and only has 100 bytes in its fifth cluster
	tail := make([]byte, 8*4096)

	copy(tail[4*4096:], f.files["big.bin"][4*4096:4*4096+100])

	f.want["tail.bin"] = image.HashBytes(tail)
}

// checkCompression checks that a file in a directory with compression takes up less space. We can't
// use a copy of the file for this, as Windows 11 would share the original's extents.
func (f *featuresTest) checkCompression() {
	f.mustRunPS(`New-Item -ItemType Directory {{l}}:\packed | Out-Null`)
	f.runTool("compress", `{{l}}:\packed`)
	f.mustRunPS(`[IO.File]::WriteAllBytes('{{l}}:\packed\text.txt', [IO.File]::ReadAllBytes('{{l}}:\text.txt'))
{{flush}}`)

	f.want["packed/text.txt"] = f.want["text.txt"]
	sizes := findField(f.runTool("info", `{{l}}:\packed\text.txt`), `size=(\d+/\d+/\d+/\d+)`)

	f.c.Expect(sizes != "", "B4: no sizes")

	sum := 0

	for _, size := range strings.Split(sizes, "/") {
		n, _ := strconv.Atoi(size)
		sum += n
	}

	whole := len(f.files["text.txt"])

	f.c.Expect(sum < whole/4, "B4: the compressed file takes %d bytes of %d", sum, whole)
}

func (f *featuresTest) deleteSnapshot() {
	f.mustRunPS(`Remove-Item -Recurse -Force {{l}}:\snap`)

	for _, name := range []string{"a.bin", "b.txt", "c.txt"} {
		delete(f.want, "snap/"+name)
	}
}
