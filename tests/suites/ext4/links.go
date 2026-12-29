// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:    "E6",
		Name:  "ext4-links",
		Run:   testLinks,
		Title: "links and special files: relative/absolute/drive/LX symlinks, hard links sharing file ID, FIFOs and device nodes (read and write round-trip)",
	})
}

const linksScript = `
$r = @()
$r += "rel="     + (Get-Content -LiteralPath '{{l}}:\rel')
$r += "dirlink=" + (Get-Content -LiteralPath '{{l}}:\dirlink\f.txt')
$r += "up="      + (Get-Content -LiteralPath '{{l}}:\d\up')
$r += "relattr=" + (Get-Item -LiteralPath '{{l}}:\rel' -Force).Attributes
$r += "folders=" + ((Get-ChildItem -LiteralPath '{{l}}:\' -Directory -Attributes ReparsePoint).Name -join '+')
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

var fileIDsRE = regexp.MustCompile(`ids=(\S+)/(\S+)`)

func testLinks(c *harness.Ctx) {
	part := makePartition(c, "e6", createLinks(c), 64)

	changeWithDebugfs(c, part.image, "mknod chr c 1 3", "mknod blk b 8 1")

	want := readHostTree(c, part.image, 512)
	d := newDisk(c, "e6", "E6 links", part)

	checkLinksFromLinux(c, d, want)
	checkLinksFromWindows(c, d)
}

// createLinks creates links and a FIFO in a directory, and returns its path.
func createLinks(c *harness.Ctx) string {
	dir := c.Path("e6src")

	must := func(err error) { c.Must(err, "building E6 links source tree") }

	os.RemoveAll(dir)
	must(os.MkdirAll(filepath.Join(dir, "d", "inner"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "d", "inner", "f.txt"), []byte("through a link\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "target.txt"), []byte("target\n"), 0o644))

	for name, target := range map[string]string{
		"rel":      "target.txt",
		"dirlink":  "d/inner",
		"d/up":     "../target.txt",
		"abs":      "/etc/passwd",
		"dangling": "missing",
		"slow":     strings.Repeat("s/", 200) + "x", // too long to fit into the inode
	} {
		must(os.Symlink(target, filepath.Join(dir, name)))
	}

	must(os.Link(filepath.Join(dir, "target.txt"), filepath.Join(dir, "hard.txt")))
	must(syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o644))

	return dir
}

// checkLinksFromLinux checks that the links are visible on a read-only disk and have the correct
// targets.
func checkLinksFromLinux(c *harness.Ctx, d *testDisk, want ext4img.Tree) {
	hash := hashImage(c, d.path)

	d.attach(harness.DiskOpts{ReadOnly: true})

	got := d.readTree()

	copyDeviceNodeMetadata(want, got)
	checkTree(c, d.what, want, got)

	out := d.runPS(linksScript, 5*time.Minute)

	for _, text := range []string{
		"rel=target", "dirlink=through a link", "up=target", "relattr=", "ReparsePoint", "folders=dirlink\r\n",
		"target=target.txt", "abs=refused", "dangling=refused", "fifo=refused",
	} {
		c.Expect(strings.Contains(out, text), "E6 links: expected %q in:\n%s", text, out)
	}

	c.Expect(strings.Contains(strings.ToLower(out), "0xa000001d"),
		"E6: absolute symlink is not an LX symlink:\n%s", out)

	ids := fileIDsRE.FindStringSubmatch(out)

	c.Expect(ids != nil && ids[1] == ids[2], "E6: hard links reported different file IDs:\n%s", out)
	c.Detach(d.id)
	checkUnchanged(c, d.path, hash, "E6 links read-only")
}

// copyDeviceNodeMetadata copies the fields that Windows can't query for device nodes, as these
// can't be opened.
func copyDeviceNodeMetadata(want, got ext4img.Tree) {
	for path, entry := range got {
		known := want[path]

		if known == nil || (entry.Typ != 'c' && entry.Typ != 'b') {
			continue
		}

		entry.Perm, entry.UID, entry.GID = known.Perm, known.UID, known.GID
		entry.Mtime, entry.Nsec = known.Mtime, known.Nsec
	}
}

// checkLinksFromWindows checks that hard links and symlinks created by Windows (relative, with a
// drive letter, long ones, LX) are correct for Linux.
func checkLinksFromWindows(c *harness.Ctx, d *testDisk) {
	d.attach(harness.DiskOpts{NVMe: true})
	d.runTool("LINKS_OK", `links {{l}}:\`, 5*time.Minute)
	d.dismount()

	img := d.extract()

	checkClean(c, img, "E6")

	tree := readHostTree(c, img, 512)

	for name, target := range map[string]string{
		"sym_drv": "/mnt/c/Windows/win.ini",
		"sym_lx":  "/usr/local/bin/example",
		"sym_rel": "hard1.txt",
	} {
		entry := tree[name]

		c.Expect(entry != nil && entry.Content == "->"+target, "E6: %s should lead to %s: %+v", name, target, entry)
	}

	c.Expect(tree["hard1.txt"] != nil && tree["hard1.txt"].Links == 1, "E6 hard link: %+v", tree["hard1.txt"])
	d.remove(img)
}
