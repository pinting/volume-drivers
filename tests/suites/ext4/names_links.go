// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"volume-drivers.test/internal/targets/fs/ext4img"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/common/report"
)

func init() {
	register(harness.Test{
		ID:    "E3",
		Name:  "ext4-names",
		Run:   testNames,
		Title: "names: UTF-8, invalid UTF-8, Windows-forbidden chars, 255-byte names, a/A siblings, reserved device names, trailing dots/spaces (read and write round-trip)",
	})
	register(harness.Test{
		ID:    "E6",
		Name:  "ext4-links",
		Run:   testLinks,
		Title: "links and special files: relative/absolute/drive/LX symlinks, hard links sharing file ID, FIFOs and device nodes (read and write round-trip)",
	})
}

// ---- E3: Names ----

const namesCheckPS = `
$r = @()
$r += "exact="     + (Get-Content -LiteralPath '{{l}}:\case')
$r += "upper="     + (Get-Content -LiteralPath '{{l}}:\CASE')
$r += "ci="        + (Get-Content -LiteralPath '{{l}}:\日本語のファイル名')
$r += "unique-ci=" + (Get-Content -LiteralPath '{{l}}:\ελληνικά' -ErrorAction SilentlyContinue)
$r += "con="       + [IO.File]::ReadAllText('\\?\{{l}}:\CON')
$r += "count="     + (Get-ChildItem -LiteralPath '{{l}}:\' -Force).Count
$r += "wild="      + ((Get-ChildItem -Path '{{l}}:\ca*' -Force | Sort-Object Name -CaseSensitive | ForEach-Object Name) -join ',')
$r
`

func testNames(c *harness.Ctx) {
	dir := c.Path("e3src")
	os.RemoveAll(dir)
	c.Must(os.MkdirAll(dir, 0o755), "creating %s", dir)

	names := []string{
		"日本語のファイル名", "emoji 🎉🦀", "e\u0301 combining", "é precomposed", "Ελληνικά", "עברית", "한국어",
		"bad \xff\xfe bytes", "lone \xc3", "\xed\xa0\x80 surrogate",
		"a:b", "q?", "star*", "pipe|", "lt<gt>", "quote\"", "back\\slash", "ctl\x01\x1f",
		strings.Repeat("n", 255), strings.Repeat("ü", 127) + "x",
		"case", "CASE", "Case",
		"CON", "nul.txt", "com1", "LPT9.log", "AUX",
		"trailing dot.", "trailing space ", " leading space", "..dots", "...",
		"$MFT", "$Extend", "desktop.ini", "~$lock",
	}
	indexOf := map[string]string{}
	for i, name := range names {
		indexOf[name] = strconv.Itoa(i)
		c.Must(os.WriteFile(filepath.Join(dir, name), []byte(strconv.Itoa(i)), 0o644), "writing %q", name)
	}
	c.Must(os.MkdirAll(filepath.Join(dir, "sub dir.", "ünï"), 0o755), "mkdir")
	c.Must(os.WriteFile(filepath.Join(dir, "sub dir.", "ünï", "deep\xff"), []byte("deep"), 0o644), "write deep")

	part := mkfsExt4(c, "e3", dir, 64)
	want := hostManifest(c, part.img, 512)
	c.Expect(len(want) >= len(names), "host core read %d entries, expected >= %d", len(want), len(names))

	disk := wrapMBR(c, "e3", part, 512)
	os.Remove(part.img)
	defer os.Remove(disk)

	// Pass 1: Read-only verification of all Linux-created edge-case names.
	origHash := imageHash(c, disk)
	diskNum := c.Attach("e3", disk, harness.DiskOpts{ReadOnly: true})
	letter := waitExt4Volumes(c, diskNum, 1, "E3 names")[1].Letter()
	expectManifest(c, "E3 names", want, guestWalk(c, letter+`:\`))

	out := c.PS(harness.RenderPS(namesCheckPS, map[string]string{"l": letter}), 5*time.Minute).Stdout
	for _, wantLine := range []string{
		"exact=" + indexOf["case"],
		"upper=" + indexOf["CASE"],
		"ci=" + indexOf["日本語のファイル名"],
		"unique-ci=" + indexOf["Ελληνικά"],
		"con=" + indexOf["CON"],
	} {
		c.Expect(strings.Contains(out, wantLine), "E3 names: expected %q in:\n%s", wantLine, out)
	}
	c.Detach("e3")
	expectImageUnchanged(c, disk, origHash, "E3 names read-only")

	// Pass 2: Writable round-trip (Windows creates Unicode, escapes, 255B, reserved, case-only rename).
	diskNum = c.Attach("e3", disk, harness.DiskOpts{NVMe: true})
	letter = waitExt4Volumes(c, diskNum, 1, "E3 names write")[1].Letter()
	wout := runE4Test(c, fmt.Sprintf(`names %s:\win_names`, letter), 5*time.Minute)
	c.Expect(strings.Contains(wout, "NAMES_OK"), "E3 names write:\n%s", wout)
	dismountAndVerify(c, "e3", diskNum, letter, disk, "E3 names write round-trip", guestWalk(c, letter+`:\`), 512)
}

// ---- E6: Links & Special Files ----

const linksCheckPS = `
$r = @()
$r += "rel="     + (Get-Content -LiteralPath '{{l}}:\rel')
$r += "dirlink=" + (Get-Content -LiteralPath '{{l}}:\dirlink\f.txt')
$r += "up="      + (Get-Content -LiteralPath '{{l}}:\d\up')
$r += "relattr=" + (Get-Item -LiteralPath '{{l}}:\rel' -Force).Attributes
$r += "target="  + (Get-Item -LiteralPath '{{l}}:\rel' -Force).Target
try { Get-Content -LiteralPath '{{l}}:\abs' -ErrorAction Stop; $r += "abs=read" } catch { $r += "abs=refused" }
try { Get-Content -LiteralPath '{{l}}:\dangling' -ErrorAction Stop; $r += "dangling=read" } catch { $r += "dangling=refused" }
try { [IO.File]::OpenRead('{{l}}:\fifo').Close(); $r += "fifo=opened" } catch { $r += "fifo=refused" }
$id1 = (fsutil file queryfileid '{{l}}:\target.txt') -replace '\s',''
$id2 = (fsutil file queryfileid '{{l}}:\hard.txt') -replace '\s',''
$r += "ids=$id1/$id2"
$r += "rp=" + ((fsutil reparsepoint query '{{l}}:\abs') -join ' ')
$r
`

func testLinks(c *harness.Ctx) {
	dir := c.Path("e6src")
	os.RemoveAll(dir)
	must := func(err error) { c.Must(err, "building E6 links source tree") }
	must(os.MkdirAll(filepath.Join(dir, "d", "inner"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "d", "inner", "f.txt"), []byte("through a link\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "target.txt"), []byte("target\n"), 0o644))
	must(os.Symlink("target.txt", filepath.Join(dir, "rel")))
	must(os.Symlink("d/inner", filepath.Join(dir, "dirlink")))
	must(os.Symlink("../target.txt", filepath.Join(dir, "d", "up")))
	must(os.Symlink("/etc/passwd", filepath.Join(dir, "abs")))
	must(os.Symlink("missing", filepath.Join(dir, "dangling")))
	must(os.Symlink(strings.Repeat("s/", 200)+"x", filepath.Join(dir, "slow")))
	must(os.Link(filepath.Join(dir, "target.txt"), filepath.Join(dir, "hard.txt")))
	must(syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o644))

	part := mkfsExt4(c, "e6", dir, 64)
	runDebugfs(c, part.img, "mknod chr c 1 3", "mknod blk b 8 1")
	want := hostManifest(c, part.img, 512)

	disk := wrapMBR(c, "e6", part, 512)
	os.Remove(part.img)
	defer os.Remove(disk)

	// Pass 1: Read-only check of Linux symlinks, hard links, FIFO, and device nodes.
	origHash := imageHash(c, disk)
	diskNum := c.Attach("e6", disk, harness.DiskOpts{ReadOnly: true})
	letter := waitExt4Volumes(c, diskNum, 1, "E6 links")[1].Letter()
	got := guestWalk(c, letter+`:\`)
	copyDeviceNodeMetadata(want, got)
	expectManifest(c, "E6 links", want, got)

	out := c.PS(harness.RenderPS(linksCheckPS, map[string]string{"l": letter}), 5*time.Minute).Stdout
	for _, wantText := range []string{
		"rel=target", "dirlink=through a link", "up=target", "relattr=", "ReparsePoint",
		"target=target.txt", "abs=refused", "dangling=refused", "fifo=refused",
	} {
		c.Expect(strings.Contains(out, wantText), "E6 links: expected %q in:\n%s", wantText, out)
	}
	c.Expect(strings.Contains(strings.ToLower(out), "0xa000001d"), "E6: absolute symlink is not an LX symlink:\n%s", out)
	ids := regexp.MustCompile(`ids=(\S+)/(\S+)`).FindStringSubmatch(out)
	c.Expect(len(ids) == 3 && ids[1] == ids[2], "E6: hard links reported different file IDs:\n%s", out)
	c.Detach("e6")
	expectImageUnchanged(c, disk, origHash, "E6 links read-only")

	// Pass 2: Writable round-trip (Windows creates hard links and relative/drive/slow/LX symlinks).
	diskNum = c.Attach("e6", disk, harness.DiskOpts{NVMe: true})
	letter = waitExt4Volumes(c, diskNum, 1, "E6 links write")[1].Letter()
	wout := runE4Test(c, fmt.Sprintf(`links %s:\`, letter), 5*time.Minute)
	c.Expect(strings.Contains(wout, "LINKS_OK"), "E6 links write:\n%s", wout)

	dismountAndDetach(c, "e6", diskNum, letter)
	imgs := extractExt4Partitions(c, disk)
	c.Expect(len(imgs) == 1, "E6: expected 1 ext4 partition")
	defer os.Remove(imgs[0])

	e2out, err := exec.Command("e2fsck", "-fn", imgs[0]).CombinedOutput()
	c.Expect(err == nil, "E6 e2fsck failed: %v\n%s", err, report.Tail(string(e2out), 3000))
	host := hostManifest(c, imgs[0], 512)
	c.Expect(host["sym_drv"] != nil && host["sym_drv"].Content == "->/mnt/c/Windows/win.ini", "E6 drive symlink: %+v", host["sym_drv"])
	c.Expect(host["sym_lx"] != nil && host["sym_lx"].Content == "->/usr/local/bin/example", "E6 LX symlink: %+v", host["sym_lx"])
	c.Expect(host["sym_rel"] != nil && host["sym_rel"].Content == "->hard1.txt", "E6 rel symlink: %+v", host["sym_rel"])
	c.Expect(host["hard1.txt"] != nil && host["hard1.txt"].Links == 1, "E6 hard link: %+v", host["hard1.txt"])
}

// copyDeviceNodeMetadata aligns fields Windows cannot query on unopenable char/block devices.
func copyDeviceNodeMetadata(want, got ext4img.Tree) {
	for path, entry := range got {
		if entry.Typ == 'c' || entry.Typ == 'b' {
			w := want[path]
			entry.Perm, entry.UID, entry.GID, entry.Mtime, entry.Nsec = w.Perm, w.UID, w.GID, w.Mtime, w.Nsec
		}
	}
}
