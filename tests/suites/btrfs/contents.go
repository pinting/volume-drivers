// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
)

// the directory might already exist on the volume
const copyFilesScript = `
foreach ($folder in {{folders}}) {
    robocopy {{from}} "{{l}}:\$folder" /E /IS /IT /IM /R:0 /W:0 /NFL /NDL /NJH /NP | Out-String | Set-Variable out
    if ($LASTEXITCODE -ge 8) { throw "robocopy: $LASTEXITCODE $out" }
}
Remove-Item -Recurse -Force {{from}}
{{flush}}
exit 0`

// putFiles copies files to a directory on a volume ("" for the root), overwriting any that exist,
// and flushes the volume.
func putFiles(c *harness.Ctx, letter string, files image.Files, folders ...string) {
	const inGuest = `C:\wlfiles`

	dir := c.Path("put_files")

	c.Must(files.Write(dir), "writing files")

	defer os.RemoveAll(dir)

	c.Must(c.Guest.PushTree(dir, inGuest), "pushing files")
	c.MustRunPS(renderPS(copyFilesScript, letter, "from", inGuest, "folders", quoteList(folders)), 5*time.Minute)
}

// quoteList converts a list of strings to PowerShell syntax.
func quoteList(list []string) string {
	var quoted []string

	for _, item := range list {
		quoted = append(quoted, vm.Quote(item))
	}

	return strings.Join(quoted, ",")
}

const readHashesScript = `
$sha = [Security.Cryptography.SHA256]::Create()
$i = 0
foreach ($n in {{names}}) {
    try {
        $h = ($sha.ComputeHash([IO.File]::ReadAllBytes("{{l}}:\$n")) | ForEach-Object { $_.ToString('x2') }) -join ''
    } catch {
        $h = 'ERROR'
    }
    "FILE $i $h"
    $i++
}`

var fileHashRE = regexp.MustCompile(`FILE (\d+) (\w+)`)

// readHashes returns the hash of each file as read in the guest, or "ERROR" if it can't be read.
func readHashes(c *harness.Ctx, letter string, names image.Tree) map[string]string {
	list := slices.Sorted(maps.Keys(names))
	quoted := strings.ReplaceAll(quoteList(list), "/", `\`)
	out := c.RunPS(renderPS(readHashesScript, letter, "names", quoted), 10*time.Minute).Stdout
	hashes := map[string]string{}

	for _, found := range fileHashRE.FindAllStringSubmatch(out, -1) {
		i, _ := strconv.Atoi(found[1])
		hashes[list[i]] = found[2]
	}

	c.Expect(len(hashes) == len(names), "%s: reading the files:\n%s", c.Test.ID, report.Tail(out, 2000))

	return hashes
}

// checkOverlapped reads a file of whole pages with many unbuffered requests at once, which takes
// another way through the driver than reading it normally. As many pages as given have to fail, and
// the others have to be right.
func checkOverlapped(c *harness.Ctx, letter, name string, failed int) {
	out := runTool(c, "overlapped", letter+`:\`+strings.ReplaceAll(name, "/", `\`))

	c.Logf("%s: %s: %s", c.Test.ID, name, strings.TrimSpace(out))
	c.Expect(strings.Contains(out, fmt.Sprintf(" failed=%d different=0", failed)),
		"%s: overlapped reads of %s: %s", c.Test.ID, name, out)
}

// findDifferences returns the files in got that are different from want, sorted by name. If orError
// is set, files that can't be read don't count.
func findDifferences(want image.Tree, got map[string]string, orError bool) []string {
	var different []string

	for name, hash := range want {
		if got[name] != hash && !(orError && got[name] == "ERROR") {
			different = append(different, name+": "+got[name])
		}
	}

	slices.Sort(different)

	return different
}

// showErrorScript prints Windows' errors for a directory and a file that can't be read.
const showErrorScript = `
Get-ChildItem {{l}}:\ -ErrorVariable e -ErrorAction SilentlyContinue | ForEach-Object Name
"$e"
try { [void][IO.File]::ReadAllBytes('{{l}}:\{{name}}') } catch { "$_" }`

// checkFiles checks that the guest reads the correct contents for all files in want.
func checkFiles(c *harness.Ctx, letter string, want image.Tree, when string) {
	bad := findDifferences(want, readHashes(c, letter, want), false)

	if len(bad) == 0 {
		return
	}

	name, _, _ := strings.Cut(bad[0], ": ")
	script := renderPS(showErrorScript, letter, "name", strings.ReplaceAll(name, "/", `\`))

	c.Logf("%s, %s: %s", c.Test.ID, when, strings.TrimSpace(c.RunPS(script, time.Minute).Stdout))
	c.Fatalf("%s, %s: %d of %d files read wrong: %s",
		c.Test.ID, when, len(bad), len(want), report.Head(strings.Join(bad, "; "), 1200))
}

// checkHostFiles checks that Linux finds no errors in the filesystem in img, and that it has all
// files in want. There can be others as well.
func checkHostFiles(c *harness.Ctx, img string, want image.Tree, when string) {
	what := c.Test.ID + ", " + when

	c.HostCheckFS(img, what)

	bad := findDifferences(want, c.HostReadFS(img), false)

	c.Expect(len(bad) == 0,
		"%s: Linux finds %d of %d files wrong: %s", what, len(bad), len(want), report.Head(strings.Join(bad, "; "), 1200))
}

// verifyVolume checks the files in the guest, mounts the volume again, checks them again, and then
// checks them on the host.
func verifyVolume(c *harness.Ctx, v *harness.Volume, want image.Tree, what string) {
	checkTree(c, v, want, what+", as written")
	v.Remount()
	checkTree(c, v, want, what+", reopened")
	v.Eject()
	v.LastVerify(want)
}

// checkTree checks that a volume has exactly these files.
func checkTree(c *harness.Ctx, v *harness.Volume, want image.Tree, what string) {
	differences := image.CompareTrees(want, c.HashGuestTree(v.Letter+`:\`))

	c.Expect(len(differences) == 0,
		"%s: the files differ: %s", what, report.Head(strings.Join(differences, "; "), 1500))
}
