// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
)

// raid is a profile that keeps everything readable while some of its disks fail.
type raid struct {
	profile       string
	disks, faulty int // of so many disks, so many may fail at once
}

// redundant are those profiles; with dup, one of the two copies on the only disk may fail.
var redundant = []raid{{"dup", 1, 1}, {"raid1", 2, 1}, {"raid10", 4, 1}, {"raid5", 3, 1}, {"raid6", 4, 2}}

// id makes a short name for an array of the profile: b16dup, b165.
func (r raid) id(test string) string {
	return test + strings.TrimPrefix(r.profile, "raid")
}

// tryBtrtest runs the guest tool, and says whether it succeeded.
func tryBtrtest(c *harness.Ctx, command, args string) (out string, ok bool) {
	out = strings.TrimSpace(c.RunPS(fmt.Sprintf(`cmd /c "%s %s %s 2>&1"`, c.Tool("btrtest.exe"), command, args), 20*time.Minute).Stdout)

	return out, strings.Contains(out, strings.ToUpper(command)+"_OK")
}

// btrtest runs the guest tool, which has to succeed, and returns its output.
func btrtest(c *harness.Ctx, command, args string) string {
	out, ok := tryBtrtest(c, command, args)

	c.Expect(ok, "btrtest %s %s failed:\n%s", command, args, report.Tail(out, 2000))

	return out
}

var scrubRE = regexp.MustCompile(`SCRUB errors=(\d+) recovered=(\d+)`)

// scrub runs a scrub and returns how many errors it found and repaired.
func scrub(c *harness.Ctx, letter string) (errors, recovered int) {
	out := btrtest(c, "scrub", letter)
	m := scrubRE.FindStringSubmatch(out)

	c.Expect(m != nil, "scrub says:\n%s", out)

	errors, _ = strconv.Atoi(m[1])
	recovered, _ = strconv.Atoi(m[2])

	return
}

// expectClean runs a scrub that has to find nothing.
func expectClean(c *harness.Ctx, letter, when string) {
	errors, recovered := scrub(c, letter)

	c.Expect(errors == 0, "%s, %s: a scrub finds %d errors (%d repaired)", c.Test.ID, when, errors, recovered)
}

// hashes reads files in the guest: the hash of each, or "ERROR" if it can't be read.
func hashes(c *harness.Ctx, letter string, names image.Tree) map[string]string {
	list := slices.Sorted(maps.Keys(names))
	var quoted []string

	for _, n := range list {
		quoted = append(quoted, vm.Quote(strings.ReplaceAll(n, "/", `\`)))
	}

	out := c.RunPS(fmt.Sprintf(`
$sha = [Security.Cryptography.SHA256]::Create(); $i = 0
foreach ($n in %s) {
    try { $h = ($sha.ComputeHash([IO.File]::ReadAllBytes("%s:\$n")) | ForEach-Object { $_.ToString('x2') }) -join '' } catch { $h = 'ERROR' }
    "FILE $i $h"; $i++
}`, strings.Join(quoted, ","), letter), 10*time.Minute).Stdout

	res := map[string]string{}

	for _, m := range regexp.MustCompile(`FILE (\d+) (\w+)`).FindAllStringSubmatch(out, -1) {
		i, _ := strconv.Atoi(m[1])
		res[list[i]] = m[2]
	}

	c.Expect(len(res) == len(names), "%s: reading the files:\n%s", c.Test.ID, report.Tail(out, 2000))

	return res
}

// differences returns the files of got that aren't as in want, in order; with orError, one that can't be read is none.
func differences(want image.Tree, got map[string]string, orError bool) (bad []string) {
	for n, h := range want {
		if got[n] != h && !(orError && got[n] == "ERROR") {
			bad = append(bad, n+": "+got[n])
		}
	}

	slices.Sort(bad)

	return
}

// expectFiles has the guest read all files of want right.
func expectFiles(c *harness.Ctx, letter string, want image.Tree, when string) {
	bad := differences(want, hashes(c, letter, want), false)

	if len(bad) == 0 {
		return
	}

	name, _, _ := strings.Cut(bad[0], ": ")

	c.Logf("%s, %s: %s", c.Test.ID, when, strings.TrimSpace(c.RunPS(fmt.Sprintf(
		`Get-ChildItem %[1]s:\ -ErrorVariable e -ErrorAction SilentlyContinue | ForEach-Object Name; "$e"; try { [void][IO.File]::ReadAllBytes('%[1]s:\%[2]s') } catch { "$_" }`,
		letter, strings.ReplaceAll(name, "/", `\`)), time.Minute).Stdout))

	c.Fatalf("%s, %s: %d of %d files read wrong: %s", c.Test.ID, when, len(bad), len(want), report.Head(strings.Join(bad, "; "), 1200))
}

// expectHostFiles has Linux find the file system in img whole, with all files of want (and maybe others).
func expectHostFiles(c *harness.Ctx, img string, want image.Tree, when string) {
	what := c.Test.ID + ", " + when

	c.HostCheckFS(img, what)

	bad := differences(want, c.HostReadFS(img), false)

	c.Expect(len(bad) == 0, "%s: Linux finds %d of %d files wrong: %s", what, len(bad), len(want), report.Head(strings.Join(bad, "; "), 1200))
}

// awaitVolumePS waits until the volume of a letter (%[1]s) can be used.
const awaitVolumePS = `
for ($i = 0; $i -lt 30 -and -not (Test-Path %[1]s:\); $i++) { Start-Sleep 1 }
if (-not (Test-Path %[1]s:\)) { throw 'the volume %[1]s: is not there' }
`

func awaitVolume(c *harness.Ctx, letter string) {
	c.MustRunPS(fmt.Sprintf(awaitVolumePS, letter), 2*time.Minute)
}

// putFiles copies files into folders of a volume ("" is its root), over those that are there, and flushes it.
func putFiles(c *harness.Ctx, letter string, files image.Files, folders ...string) {
	const inGuest = `C:\wlfiles`
	dir := c.Path("put_files")

	c.Must(files.Write(dir), "writing files")

	defer os.RemoveAll(dir)

	c.Must(c.Guest.PushTree(dir, inGuest), "pushing files")
	c.MustRunPS(fmt.Sprintf(`foreach ($d in '%[2]s') { robocopy %[1]s "%[3]s:\$d" /E /IS /IT /IM /R:0 /W:0 /NFL /NDL /NJH /NP | Out-Null; if ($LASTEXITCODE -ge 8) { throw "robocopy: $LASTEXITCODE" } }
Remove-Item -Recurse -Force %[1]s; Write-VolumeCache %[3]s -ErrorAction Stop; exit 0`, inGuest, strings.Join(folders, "', '"), letter), 5*time.Minute)
}

// ---- file systems on the host ----

// chunkTree reads the chunks of a file system, whose devices are images, in the order of their addresses.
func chunkTree(c *harness.Ctx, devices ...string) []btrfsfs.Chunk {
	chunks, err := btrfsfs.ReadChunks(devices...)

	c.Must(err, "reading the chunk tree")
	c.Expect(len(chunks) >= 3, "the chunk tree has only %d chunks", len(chunks))

	return chunks
}

const (
	superblockAt = 64 << 10 // the first one; the second one is at 64 MiB
	superblock2  = 64 * mib
	nodeSize     = 16384
	headerSize   = 101 // struct btrfs_header
	itemSize     = 25  // struct btrfs_item
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

func crc32c(p []byte) uint32 {
	return crc32.Checksum(p, castagnoli)
}

// sign gives a block of metadata, or a superblock, the right checksum.
func sign(b []byte) {
	binary.LittleEndian.PutUint32(b, crc32c(b[32:]))
}

func field(out, pattern string) string {
	if m := regexp.MustCompile(pattern).FindStringSubmatch(out); m != nil {
		return m[1]
	}

	return ""
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")

	return strings.TrimSpace(strings.Join(l[max(0, len(l)-n):], " "))
}

// oneLine puts what a program printed on one line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
