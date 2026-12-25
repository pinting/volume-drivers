// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package ext4 contains WinExt4-specific integration tests (E1–E23) that exercise ext4
// on-disk features, partition layouts, xattrs, journaling, orphans, corruption resilience,
// and low-resources stress directly on plain disks.
package ext4

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

// register registers an ext4-specific integration test (runs on ext4@none).
func register(t harness.Test) {
	t.OnlyFS = "ext4"
	t.OnlyEnc = "none"
	harness.Register(t)
}

// ---- host-side image and walker helpers ----

type ext4Part struct {
	name string
	img  string
	size int64
}

func e4walker(c *harness.Ctx) string {
	return c.Cache("e4walk", func() any {
		out := filepath.Join(c.Root, "build", "e4walk")
		c.Must(os.MkdirAll(filepath.Dir(out), 0o755), "creating build dir for e4walk")
		c.Must(ext4img.BuildWalker(c.Root, out, ""), "building e4walk")
		return out
	}).(string)
}

func e4source(c *harness.Ctx, opts ext4img.Opts, key string) string {
	return c.Cache("e4src-"+key, func() any {
		dir := c.SharedRAMPath("e4src-" + key)
		os.RemoveAll(dir)
		c.Must(ext4img.MakeSource(dir, opts), "making ext4 source tree %s", key)
		return dir
	}).(string)
}

func buildProfile(c *harness.Ctx, p ext4img.Profile) ext4Part {
	src := e4source(c, p.O, p.SourceKey())
	img := c.Path("e4_" + p.Name + ".img")
	c.Must(ext4img.Build(p, src, img), "building profile image %s", p.Name)
	return ext4Part{name: p.Name, img: img, size: int64(p.SizeMB) << 20}
}

func mkfsExt4(c *harness.Ctx, name, srcDir string, sizeMB int, extra ...string) ext4Part {
	img := c.Path("e4_" + name + ".img")
	os.Remove(img)
	c.Must(image.Sparse(img, int64(sizeMB)<<20), "creating sparse image %s", img)
	args := append([]string{"-F", "-q", "-L", name}, extra...)
	if srcDir != "" {
		args = append(args, "-d", srcDir)
	}
	args = append(args, img)
	out, err := exec.Command("mkfs.ext4", args...).CombinedOutput()
	c.Must(err, "mkfs.ext4 %s: %s", name, out)
	return ext4Part{name: name, img: img, size: int64(sizeMB) << 20}
}

func runHostWalkScript(c *harness.Ctx, img, name, script string) {
	path := c.Path(name + ".e4script")
	c.Must(os.WriteFile(path, []byte(script), 0o644), "writing e4walk script %s", name)
	defer os.Remove(path)
	out, err := exec.Command(e4walker(c), "-w", img, "run", path).CombinedOutput()
	c.Must(err, "e4walk script %s: %s", name, out)
}

func runDebugfs(c *harness.Ctx, img string, cmds ...string) {
	for _, cmd := range cmds {
		out, err := exec.Command("debugfs", "-w", "-R", cmd, img).CombinedOutput()
		c.Must(err, "debugfs %q on %s: %s", cmd, img, out)
	}
}

// expectClean checks a file system on the host: e2fsck -fn, which changes nothing.
func expectClean(c *harness.Ctx, img, what string) {
	ok, out, err := (ext4fs.Ext4{}).Check(img)
	c.Must(err, "%s: e2fsck", what)
	c.Expect(ok, "%s: e2fsck found problems:\n%s", what, report.Tail(out, 3000))
}

// e2fsck runs e2fsck so that it changes the file system: -fy after debugfs took shortcuts, -p to
// replay the journal.
func e2fsck(c *harness.Ctx, img, options string) {
	r, err := hostexec.Run(nil, 0, "e2fsck", options, img)
	c.Must(err, "e2fsck %s", options)
	c.Expect(r.Code&^3 == 0, "e2fsck %s %s: exit code %d:\n%s", options, img, r.Code, report.Tail(r.Output(), 3000)) // 1, 2: corrected
}

func diskSizeFor(parts []ext4Part) int64 {
	total := 4 * image.MiB
	for _, p := range parts {
		total += (p.size+image.MiB-1)/image.MiB*image.MiB + image.MiB
	}
	return total
}

func wrapMBR(c *harness.Ctx, id string, part ext4Part, sector int) string {
	disk := c.Path(id + ".disk")
	os.Remove(disk)
	_, err := image.MBRDisk(disk, []image.Part{{Source: part.img, Size: part.size, MBR: 0x83}}, diskSizeFor([]ext4Part{part}), sector)
	c.Must(err, "creating MBR disk %s", disk)
	return disk
}

func wrapGPT(c *harness.Ctx, id string, parts []ext4Part, gptType string) string {
	disk := c.Path(id + ".disk")
	os.Remove(disk)
	ps := make([]image.Part, 0, len(parts))
	for _, p := range parts {
		ps = append(ps, image.Part{Source: p.img, Size: p.size, GPT: gptType})
	}
	_, err := image.GPTDisk(disk, ps, diskSizeFor(parts))
	c.Must(err, "creating GPT disk %s", disk)
	return disk
}

func hostManifest(c *harness.Ctx, img string, sector int) ext4img.Tree {
	args := []string{img, "walk"}
	if sector > 512 {
		args = []string{"-s", strconv.Itoa(sector), img, "walk"}
	}
	out, err := exec.Command(e4walker(c), args...).Output()
	if err != nil {
		msg := ""
		if ee, ok := err.(*exec.ExitError); ok {
			msg = string(ee.Stderr)
		}
		c.Fatalf("e4walk %s: %v\n%s", img, err, report.Tail(msg, 2000))
	}
	tree, err := ext4img.Parse(string(out))
	c.Must(err, "parsing e4walk manifest for %s", img)
	return tree
}

func guestWalk(c *harness.Ctx, root string) ext4img.Tree {
	tree, err := ext4fs.WalkTree(c.G, root)
	c.Must(err, "walking %s in guest", root)
	return tree
}

func imageHash(c *harness.Ctx, path string) string {
	h, err := image.FileSHA256(path)
	c.Must(err, "hashing %s", path)
	return h
}

func expectImageUnchanged(c *harness.Ctx, path, wantHash, what string) {
	c.Expect(imageHash(c, path) == wantHash, "%s: read-only disk image was modified", what)
}

// ---- manifest comparison ----

func compareManifests(want, got ext4img.Tree) []string {
	var diffs []string
	toTicks := func(sec, nsec int64) int64 { return sec*10000000 + nsec/100 }

	for path, w := range want {
		g, ok := got[path]
		if !ok {
			diffs = append(diffs, "missing: "+path)
			continue
		}
		var item []string
		if g.Typ != w.Typ {
			item = append(item, fmt.Sprintf("type %c != %c", g.Typ, w.Typ))
		}
		if g.Perm != w.Perm || g.UID != w.UID || g.GID != w.GID {
			item = append(item, fmt.Sprintf("mode/owner %04o %d:%d != %04o %d:%d",
				g.Perm, g.UID, g.GID, w.Perm, w.UID, w.GID))
		}
		if g.Ino != w.Ino {
			item = append(item, fmt.Sprintf("inode %d != %d", g.Ino, w.Ino))
		}
		if w.Typ != 'd' {
			if g.Size != w.Size {
				item = append(item, fmt.Sprintf("size %d != %d", g.Size, w.Size))
			}
			if g.Links != w.Links {
				item = append(item, fmt.Sprintf("links %d != %d", g.Links, w.Links))
			}
		}
		if g.Content != w.Content {
			item = append(item, fmt.Sprintf("content %s != %s", report.Head(g.Content, 80), report.Head(w.Content, 80)))
		}
		if g.Xattrs != w.Xattrs {
			item = append(item, fmt.Sprintf("EAs %s != %s", report.Head(g.Xattrs, 200), report.Head(w.Xattrs, 200)))
		}
		// Windows cannot represent timestamps before 1601; WinExt4 clamps those.
		if wt := toTicks(w.Mtime, w.Nsec); wt >= -116444736000000000 && toTicks(g.Mtime, g.Nsec) != wt {
			item = append(item, fmt.Sprintf("mtime %d.%09d != %d.%09d", g.Mtime, g.Nsec, w.Mtime, w.Nsec))
		}
		if len(item) > 0 {
			diffs = append(diffs, path+": "+strings.Join(item, ", "))
		}
	}
	for path := range got {
		if _, ok := want[path]; ok {
			continue
		}
		if path == "lost+found" || strings.HasPrefix(path, "lost+found/") ||
			path == "$RECYCLE.BIN" || strings.HasPrefix(path, "$RECYCLE.BIN/") {
			continue
		}
		diffs = append(diffs, "extra: "+path)
	}
	sort.Strings(diffs)
	return diffs
}

func expectManifest(c *harness.Ctx, what string, want, got ext4img.Tree) {
	diffs := compareManifests(want, got)
	c.Expect(len(diffs) == 0, "%s: %d manifest difference(s):\n%s",
		what, len(diffs), report.Head(strings.Join(diffs, "\n"), 4000))
}
