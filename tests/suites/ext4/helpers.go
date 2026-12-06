// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package ext4 contains WinExt4-specific integration tests (E1–E16) that exercise ext4
// on-disk features, partition layouts, xattrs, journaling, orphans, corruption resilience,
// and low-resources stress directly on plain disks.
package ext4

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/ext4img"
	"volume-drivers.test/internal/fs"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/image"
	"volume-drivers.test/internal/report"
	"volume-drivers.test/internal/vm"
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
		out := c.Path("e4walk")
		c.Must(ext4img.BuildWalker(c.Root, out, false), "building e4walk")
		return out
	}).(string)
}

func e4source(c *harness.Ctx, opts ext4img.Opts, key string) string {
	return c.Cache("e4src-"+key, func() any {
		dir := c.Path("e4src-" + key)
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
	tree, err := fs.WalkExt4Tree(c.G, root)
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

// ---- guest-side WinExt4 disk helpers ----

func waitExt4Volumes(c *harness.Ctx, diskNum, wantCount int, what string) map[int]fs.Ext4Volume {
	var found map[int]fs.Ext4Volume
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
		vols, err := fs.ListExt4Volumes(c.G)
		c.Must(err, "listing WinExt4 volumes")
		found = map[int]fs.Ext4Volume{}
		for _, v := range vols {
			if v.Disk == diskNum {
				found[v.Part] = v
			}
		}
		ready := len(found) >= wantCount
		for _, v := range found {
			ready = ready && v.Letter() != ""
		}
		if ready || time.Now().After(deadline) {
			break
		}
	}
	c.Expect(len(found) == wantCount, "%s: WinExt4 mounted %d volume(s) on disk %d, want %d: %v\n%s",
		what, len(found), diskNum, wantCount, found, report.Tail(fs.ReadExt4Log(c.G), 3000))
	for part, v := range found {
		c.Expect(v.Letter() != "", "%s: partition %d (%s) got no drive letter", what, part, v.GUID)
	}
	return found
}

func runE4Test(c *harness.Ctx, args string, timeout time.Duration) string {
	cmd := fmt.Sprintf(`cmd /c "%s %s 2>&1"; "RC=$LASTEXITCODE"`, c.Tool("e4test.exe"), args)
	r := c.PS(cmd, timeout)
	c.Expect(strings.Contains(r.Stdout, "RC=0"), "e4test %s failed:\n%s", args, report.Tail(r.Stdout, 3000))
	return r.Stdout
}

func ejectDisk(c *harness.Ctx, id string) string {
	return c.PS(c.Tool("ejector.exe")+" "+vm.SerialOf(id), 0).Stdout
}

// ejectClean safely removes a USB disk (retrying briefly for transient Explorer/Defender handles)
// and detaches it from QEMU.
func ejectClean(c *harness.Ctx, id string) {
	var out string
	for attempt := 0; attempt < 5; attempt++ {
		out = ejectDisk(c, id)
		if strings.Contains(out, "EJECT_OK") {
			break
		}
		time.Sleep(2 * time.Second)
	}
	c.Expect(strings.Contains(out, "EJECT_OK"), "safe removal of %s failed:\n%s", id, out)
	c.Detach(id)
	c.G.WaitDiskGone(vm.SerialOf(id), time.Minute)
}

// dismountAndDetach locks, dismounts, offlines, and detaches a single-partition ext4 disk.
func dismountAndDetach(c *harness.Ctx, id string, diskNum int, letter string) {
	c.Must((fs.Ext4{}).UnmountOwnVolume(c.G, diskNum, letter), "unmounting %s (%s:)", id, letter)
	c.Detach(id)
}

// extractExt4Partitions scans disk at MiB boundaries for ext4 superblocks and extracts each
// partition into a temporary file on the host.
func extractExt4Partitions(c *harness.Ctx, disk string) []string {
	f, err := os.Open(disk)
	c.Must(err, "opening %s", disk)
	defer f.Close()
	st, err := f.Stat()
	c.Must(err, "stat %s", disk)

	var out []string
	sb := make([]byte, 1024)
	for off := int64(0); off+2048 <= st.Size(); off += image.MiB {
		if _, err := f.ReadAt(sb, off+1024); err != nil {
			break
		}
		if sb[56] != 0x53 || sb[57] != 0xef {
			continue
		}
		bs := int64(1024) << binary.LittleEndian.Uint32(sb[24:])
		blocks := int64(binary.LittleEndian.Uint32(sb[4:]))
		if binary.LittleEndian.Uint32(sb[96:])&0x80 != 0 { // INCOMPAT_64BIT
			blocks |= int64(binary.LittleEndian.Uint32(sb[0x150:])) << 32
		}
		size := blocks * bs
		if bs > 65536 || size <= 0 || off+size > st.Size() {
			continue
		}
		img := c.Path(fmt.Sprintf("%s_fs%d.img", filepath.Base(disk), len(out)))
		os.Remove(img)
		c.Must(image.CopyRegion(disk, off, img, 0, size, true), "extracting ext4 partition at offset %d", off)
		out = append(out, img)
		off += (size+image.MiB-1)/image.MiB*image.MiB - image.MiB
	}
	return out
}

// verifyAllClean checks every ext4 partition on disk with e2fsck -fn and (when requireClean)
// verifies dumpe2fs reports a clean filesystem state without needs_recovery.
func verifyAllClean(c *harness.Ctx, disk, what string, requireClean bool) {
	imgs := extractExt4Partitions(c, disk)
	c.Expect(len(imgs) > 0, "%s: no ext4 partitions found on %s", what, disk)
	cleanRE := regexp.MustCompile(`Filesystem state:\s+clean`)
	for i, img := range imgs {
		out, err := exec.Command("e2fsck", "-fn", img).CombinedOutput()
		c.Expect(err == nil, "%s (fs %d): e2fsck failed: %v\n%s", what, i, err, report.Tail(string(out), 3000))
		if requireClean {
			dump, _ := exec.Command("dumpe2fs", "-h", img).CombinedOutput()
			c.Expect(cleanRE.Match(dump) && !strings.Contains(string(dump), "needs_recovery"),
				"%s (fs %d): filesystem not left clean:\n%s", what, i, report.Head(string(dump), 2000))
		}
		os.Remove(img)
	}
}

// dismountAndVerify cleanly dismounts a single-partition ext4 disk, runs e2fsck -fn,
// and optionally compares the host core's walk against the guest's last walk.
func dismountAndVerify(c *harness.Ctx, id string, diskNum int, letter, disk, what string, guestTree ext4img.Tree, sector int) {
	dismountAndDetach(c, id, diskNum, letter)
	imgs := extractExt4Partitions(c, disk)
	c.Expect(len(imgs) == 1, "%s: expected 1 ext4 partition, found %d", what, len(imgs))
	img := imgs[0]
	defer os.Remove(img)

	out, err := exec.Command("e2fsck", "-fn", img).CombinedOutput()
	c.Expect(err == nil, "%s: e2fsck failed: %v\n%s", what, err, report.Tail(string(out), 3000))
	if guestTree != nil {
		hostTree := hostManifest(c, img, max(sector, 512))
		expectManifest(c, what+" (host vs Windows)", hostTree, guestTree)
	}
}

// singleDisk wraps a freshly made ext4 image in an MBR disk, removes the intermediate
// partition image, attaches the disk, and returns (diskPath, diskNum, driveLetter).
func attachSingleExt4(c *harness.Ctx, id string, part ext4Part, opts harness.DiskOpts, what string) (string, int, string) {
	sector := opts.Sector
	if sector == 0 {
		sector = 512
	}
	disk := wrapMBR(c, id, part, sector)
	os.Remove(part.img)
	diskNum := c.Attach(id, disk, opts)
	letter := waitExt4Volumes(c, diskNum, 1, what)[1].Letter()
	return disk, diskNum, letter
}
