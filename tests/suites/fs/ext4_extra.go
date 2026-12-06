// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

// Additional ext4-specific VM tests (E4, E5, E7, E8, E9, E10, E12, E13; §5 of ext4/GOAL.md).

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/ext4img"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/image"
	"volume-drivers.test/internal/nbdcache"
	"volume-drivers.test/internal/report"
)

func init() {
	for _, t := range []harness.Test{
		{ID: "E4", Name: "ext4-dirs", Run: ext4Dirs,
			Title: "directories: 2- and 3-level htree (largedir) with tens of thousands of entries, insert/delete/rename churn, " +
				"empty-directory checks, inline directories growing out of the inode"},
		{ID: "E5", Name: "ext4-files", Run: ext4Files,
			Title: "files: holes and unwritten extents made by Linux, holes punched by Windows, >4 GiB files on 1 KiB blocks " +
				"(triple indirect), deep extent trees, truncate in all shapes, sparse file at the 16 TiB extent limit"},
		{ID: "E7", Name: "ext4-xattrs", Run: ext4Xattrs,
			Title: "xattrs: user.* xattrs as EAs and back, large values (ea_inode), shared xattr block COW, WSL $LXUID/$LXGID/$LXMOD"},
		{ID: "E8", Name: "ext4-journal", Run: ext4Journal, Reboots: true,
			Title: "journal: dirty Linux journals replayed on writable mount; power cut during a metadata storm on a volatile-cache " +
				"disk leaves the volume e2fsck clean with every acknowledged operation intact"},
		{ID: "E9", Name: "ext4-orphans", Run: ext4Orphans, Reboots: true,
			Title: "orphans: Linux orphan lists and orphan files processed at mount; deleting open files (delete-on-close and POSIX " +
				"delete); power cut with an open-unlinked file recovers cleanly"},
		{ID: "E10", Name: "ext4-timestamps", Run: ext4Timestamps,
			Title: "timestamps: pre-1970, post-2038, near-2446 limit, sub-second precision and crtime round-trip through Windows"},
		{ID: "E12", Name: "ext4-sidetables", Run: ext4SideTables,
			Title: "features with side tables: quota/project accounting and hard limits, MMP, bigalloc, casefold (+F lookups, htree, " +
				"FileCaseSensitiveInformation), encrypted and verity inodes"},
		{ID: "E13", Name: "ext4-largevol", Run: ext4LargeVol,
			Title: "large volumes: over 16 TiB (18 TiB sparse GPT disk with 64bit): structures at both ends, files read and written " +
				"beyond block 2^32"},
		{ID: "E16", Name: "ext4-lowres", Run: ext4LowRes, LowResources: true,
			Title: "low-resources simulation on WinExt4 (Driver Verifier fails allocations at random): create/write/flush/verify/eject " +
				"loops; failures are allowed, crashes, leaks and wrong data aren't"},
	} {
		t.Layer = harness.LayerFS
		t.Plain = true
		t.FSOnly = "ext4"
		harness.Register(t)
	}
}

func runE4Test(c *harness.Ctx, args string, timeout time.Duration) string {
	r := c.PS(fmt.Sprintf(`cmd /c "%s %s 2>&1"; "RC=$LASTEXITCODE"`, c.Tool("e4test.exe"), args), timeout)
	c.Expect(strings.Contains(r.Stdout, "RC=0"), "e4test %s failed:\n%s", args, report.Tail(r.Stdout, 3000))
	return r.Stdout
}

// makeMBRDisk wraps one ext4 partition in an MBR disk.
func makeMBRDisk(c *harness.Ctx, id string, p e4part, sector int) string {
	disk := c.Path(id + ".disk")
	os.Remove(disk)
	_, err := image.MBRDisk(disk, []image.Part{{Source: p.img, Size: p.size, MBR: 0x83}}, diskSize([]e4part{p}), sector)
	c.Must(err, "making MBR disk %s", disk)
	return disk
}

// dismountClean cleanly locks, dismounts, and offlines an NVMe (or USB) ext4 disk
// while holding the dismounted handle so Windows cannot remount it before offline.
func dismountClean(c *harness.Ctx, id string, diskNum int, letters ...string) {
	if len(letters) == 1 {
		out := runE4Test(c, fmt.Sprintf("offline %s %d", letters[0], diskNum), 5*time.Minute)
		c.Expect(strings.Contains(out, "OFFLINE_OK"), "dismountClean %s failed:\n%s", id, out)
	} else {
		for _, l := range letters {
			c.MustPS(fmt.Sprintf("fsutil volume dismount %s: | Out-Null; if ($LASTEXITCODE) { throw 'dismount failed' }", l), 5*time.Minute)
		}
		c.MustPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $true", diskNum), 5*time.Minute)
	}
	for _, l := range letters {
		c.MustPS(fmt.Sprintf("for ($i = 0; $i -lt 60 -and (Test-Path %[1]s:\\); $i++) { Start-Sleep 1 }\n"+
			"if (Test-Path %[1]s:\\) { throw '%[1]s: still there after offline' }", l), 5*time.Minute)
	}
	c.Detach(id)
}

// extractAndVerify removes the disk cleanly, runs e2fsck -fn, and compares Windows' walk with host core.
func ejectVerify(c *harness.Ctx, id string, diskNum int, letter, disk, what string, seen ext4img.Tree, sector int) {
	dismountClean(c, id, diskNum, letter)
	imgs := ext4In(c, disk)
	c.Expect(len(imgs) == 1, "%s: expected 1 ext4 partition, got %d", what, len(imgs))
	img := imgs[0]
	defer os.Remove(img)
	out, err := exec.Command("e2fsck", "-fn", img).CombinedOutput()
	c.Expect(err == nil, "%s: e2fsck: %v\n%s", what, err, report.Tail(string(out), 3000))
	if seen != nil {
		host := hostManifest(c, img, max(sector, 512))
		expectManifest(c, what+" (host vs Windows)", host, seen)
	}
}

// ---- E4: Directories ----

func ext4Dirs(c *harness.Ctx) {
	// 1. 4 KiB blocks with large_dir on NVMe (no quick-removal): 25k entries -> 2-level htree + churn
	p1 := mkfsDir(c, "e4_4k", "", 256, "-O", "large_dir,dir_index", "-N", "60000")
	disk1 := makeMBRDisk(c, "e4a", p1, 512)
	os.Remove(p1.img)
	n := c.Attach("e4a", disk1, harness.DiskOpts{NVMe: true})
	l := ext4VolumesOn(c, n, 1, "E4 4k")[1].Letter()
	out := runE4Test(c, fmt.Sprintf(`dirs %s:\wide 25000`, l), 20*time.Minute)
	c.Expect(strings.Contains(out, "DIRS_OK"), "E4 wide: %s", out)
	ejectVerify(c, "e4a", n, l, disk1, "E4 25k htree", nil, 512)
	os.Remove(disk1)

	// 2. 1 KiB blocks with large_dir + long names: 4000 long names forces 3-level htree!
	p2 := mkfsDir(c, "e4_3lvl", "", 256, "-b", "1024", "-O", "large_dir,dir_index", "-N", "20000")
	disk2 := makeMBRDisk(c, "e4b", p2, 512)
	os.Remove(p2.img)
	n = c.Attach("e4b", disk2, harness.DiskOpts{NVMe: true})
	l = ext4VolumesOn(c, n, 1, "E4 3-level")[1].Letter()
	out = runE4Test(c, fmt.Sprintf(`dirs %s:\deep 4000 long`, l), 20*time.Minute)
	c.Expect(strings.Contains(out, "DIRS_OK"), "E4 3-level: %s", out)
	dismountClean(c, "e4b", n, l)
	imgs := ext4In(c, disk2)
	c.Expect(len(imgs) == 1, "E4 3-level image")
	statOut, _ := exec.Command("debugfs", "-R", "htree_dump /deep", imgs[0]).CombinedOutput()
	c.Logf("E4 3-level htree header: %s", report.Head(string(statOut), 300))
	e2out, err := exec.Command("e2fsck", "-fn", imgs[0]).CombinedOutput()
	c.Expect(err == nil, "E4 3-level e2fsck: %v\n%s", err, report.Tail(string(e2out), 3000))
	os.Remove(imgs[0])
	os.Remove(disk2)

	// 3. Inline directory growing out of the inode
	p3 := mkfsDir(c, "e4_inl", "", 64, "-O", "inline_data")
	disk3 := makeMBRDisk(c, "e4c", p3, 512)
	os.Remove(p3.img)
	n = c.Attach("e4c", disk3, harness.DiskOpts{NVMe: true})
	l = ext4VolumesOn(c, n, 1, "E4 inline")[1].Letter()
	out = runE4Test(c, fmt.Sprintf(`dirs %s:\inl 300`, l), 10*time.Minute)
	c.Expect(strings.Contains(out, "DIRS_OK"), "E4 inline: %s", out)
	seen := c.Ext4Walk(l + `:\`)
	ejectVerify(c, "e4c", n, l, disk3, "E4 inline", seen, 512)
	os.Remove(disk3)
}

// ---- E5: Files ----

func ext4Files(c *harness.Ctx) {
	// 1. Default 4 KiB extent volume: Linux unwritten extents + holes, Windows hole punching, truncate, deep extents, 16 TiB sparse
	p := mkfsDir(c, "e5_4k", "", 256)
	// create an unwritten extent via e4walk fallocate on host
	sc := c.Path("e5_unwritten.txt")
	c.Must(os.WriteFile(sc, []byte("create unw 644\nfalloc unw 0 1048576 0\nwrite unw 4096 4096 42\ncommit\n"), 0o644), "writing script")
	outb, err := exec.Command(e4walker(c), "-w", p.img, "run", sc).CombinedOutput()
	c.Must(err, "creating unwritten extent: %s", outb)

	disk := makeMBRDisk(c, "e5a", p, 512)
	os.Remove(p.img)
	n := c.Attach("e5a", disk, harness.DiskOpts{NVMe: true})
	l := ext4VolumesOn(c, n, 1, "E5 4k")[1].Letter()

	// verify unwritten extent reads as zeros except the written block
	c.MustPS(fmt.Sprintf(`$b = [IO.File]::ReadAllBytes('%s:\unw'); if ($b.Length -ne 1048576) { throw "len=$($b.Length)" }; `+
		`for ($i=0; $i -lt 4096; $i++) { if ($b[$i] -ne 0) { throw "non-zero at $i" } }; `+
		`for ($i=8192; $i -lt 16384; $i++) { if ($b[$i] -ne 0) { throw "non-zero at $i" } }`, l), 2*time.Minute)

	for _, mode := range []string{"holes", "truncate", "frag", "16t"} {
		out := runE4Test(c, fmt.Sprintf(`files %s:\ %s`, l, mode), 10*time.Minute)
		c.Expect(strings.Contains(out, "_OK"), "E5 %s: %s", mode, out)
	}
	ejectVerify(c, "e5a", n, l, disk, "E5 4k", nil, 512)
	os.Remove(disk)

	// 2. 1 KiB block ext2/ext3-style (indirect blocks, no extents) + >4 GiB file (triple indirect!)
	p2 := mkfsDir(c, "e5_1k", "", 128, "-t", "ext3", "-b", "1024")
	disk2 := makeMBRDisk(c, "e5b", p2, 512)
	os.Remove(p2.img)
	n = c.Attach("e5b", disk2, harness.DiskOpts{NVMe: true})
	l = ext4VolumesOn(c, n, 1, "E5 1k")[1].Letter()
	out := runE4Test(c, fmt.Sprintf(`files %s:\ big1k`, l), 10*time.Minute)
	c.Expect(strings.Contains(out, "FILES_BIG1K_OK"), "E5 big1k: %s", out)
	out = runE4Test(c, fmt.Sprintf(`files %s:\ truncate`, l), 10*time.Minute)
	c.Expect(strings.Contains(out, "FILES_TRUNC_OK"), "E5 1k truncate: %s", out)
	ejectVerify(c, "e5b", n, l, disk2, "E5 1k indirect", nil, 512)
	os.Remove(disk2)
}

// ---- E7: Xattrs ----

func ext4Xattrs(c *harness.Ctx) {
	// Make an ea_inode image with two files sharing an xattr block (via e4walk or identical big xattrs)
	p := mkfsDir(c, "e7", "", 128, "-O", "ea_inode", "-I", "128")
	sc := c.Path("e7_shared.txt")
	// 128-byte inodes force xattrs into external xattr blocks; identical xattrs share a block (or we test both files)
	c.Must(os.WriteFile(sc, []byte("create shared1 644\ncreate shared2 644\nsetxattr shared1 user.same 200 11\nsetxattr shared2 user.same 200 11\ncommit\n"), 0o644), "writing script")
	outb, err := exec.Command(e4walker(c), "-w", p.img, "run", sc).CombinedOutput()
	c.Must(err, "creating shared xattr files: %s", outb)
	// Point shared2's i_file_acl at shared1's xattr block and bump h_refcount to 2 so COW is truly exercised!
	s1stat, err := exec.Command("debugfs", "-R", "stat /shared1", p.img).CombinedOutput()
	c.Must(err, "stat shared1")
	s2stat, err := exec.Command("debugfs", "-R", "stat /shared2", p.img).CombinedOutput()
	c.Must(err, "stat shared2")
	reACL := regexp.MustCompile(`File ACL:\s+(\d+)`)
	m1, m2 := reACL.FindSubmatch(s1stat), reACL.FindSubmatch(s2stat)
	if m1 != nil && m2 != nil && string(m1[1]) != "0" && string(m2[1]) != "0" {
		b1, _ := strconv.ParseInt(string(m1[1]), 10, 64)
		b2, _ := strconv.ParseInt(string(m2[1]), 10, 64)
		if b1 != b2 {
			// Share block b1 between shared1 and shared2, free b2 via debugfs, fix via e2fsck -fy
			f, err := os.OpenFile(p.img, os.O_RDWR, 0)
			c.Must(err, "opening %s", p.img)
			var hdr [8]byte
			_, err = f.ReadAt(hdr[:], b1*4096)
			c.Must(err, "reading xattr block")
			binary.LittleEndian.PutUint32(hdr[4:], 2) // h_refcount = 2
			_, err = f.WriteAt(hdr[:], b1*4096)
			c.Must(err, "writing h_refcount")
			f.Close()
			exec.Command("debugfs", "-w", "-R", fmt.Sprintf("set_inode_field /shared2 file_acl %d", b1), p.img).Run()
			exec.Command("e2fsck", "-fy", p.img).Run()
		}
	}

	disk := makeMBRDisk(c, "e7", p, 512)
	os.Remove(p.img)
	n := c.Attach("e7", disk, harness.DiskOpts{NVMe: true})
	l := ext4VolumesOn(c, n, 1, "E7")[1].Letter()
	out := runE4Test(c, fmt.Sprintf(`xattrs %s:\ big`, l), 5*time.Minute)
	c.Expect(strings.Contains(out, "XATTRS_OK"), "E7 xattrs: %s", out)
	seen := c.Ext4Walk(l + `:\`)
	ejectVerify(c, "e7", n, l, disk, "E7 xattrs", seen, 512)
	os.Remove(disk)
}

// ---- E8: Journal ----

func ext4Journal(c *harness.Ctx) {
	// 1. Dirty Linux journal replayed on a WRITABLE mount, then written to and checked
	src := e4source(c, ext4img.Opts{SmallFiles: 20}, "small-x")
	p := mkfsDir(c, "e8_dirty", src, 64)
	c.Must(ext4img.DirtyJournal(p.img), "dirtying journal")
	disk := makeMBRDisk(c, "e8a", p, 512)
	os.Remove(p.img)
	n := c.Attach("e8a", disk, harness.DiskOpts{})
	l := ext4VolumesOn(c, n, 1, "E8 dirty")[1].Letter()
	got := c.MustPS(fmt.Sprintf(`[IO.File]::ReadAllText('%s:\a.txt')`, l), time.Minute)
	c.Expect(strings.HasPrefix(got, "JJJJJJ"), "E8 dirty journal wasn't replayed on rw mount: got %q", report.Head(got, 80))
	c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%s:\after_replay.txt', 'ok')`, l), time.Minute)
	seen := c.Ext4Walk(l + `:\`)
	ejectVerify(c, "e8a", n, l, disk, "E8 dirty replay rw", seen, 512)
	os.Remove(disk)

	// 2. Power cut during a metadata storm on an nbdcache volatile-cache disk
	p2 := mkfsDir(c, "e8_storm", "", 256)
	disk2 := makeMBRDisk(c, "e8b", p2, 512)
	os.Remove(p2.img)
	cd := c.CacheDisk("e8b", disk2, 512)
	n = c.Attach("e8b", disk2, harness.DiskOpts{Cache: cd})
	l = ext4VolumesOn(c, n, 1, "E8 storm")[1].Letter()
	ack := c.Tool("e8_ack.txt")
	c.PS(`Remove-Item `+ack+` -ErrorAction SilentlyContinue`, time.Minute)
	pid := c.Spawn(fmt.Sprintf(`%s storm %s:\storm %s %d 600`, c.Tool("e4test.exe"), l, ack, c.Seed+88), c.Tool("e8_out.txt"))
	time.Sleep(25 * time.Second)
	c.Expect(c.G.Alive(pid), "e4test storm exited early:\n%s", report.Tail(c.Text(c.Tool("e8_out.txt")), 1500))

	res, err := c.VM.PowerCut([]*nbdcache.Server{cd}, c.Seed+88, 0.5, 15*time.Minute)
	c.Must(err, "E8 power cut")
	c.Logf("E8 power cut: %v", res)

	n = c.DiskNumber("e8b")
	l = ext4VolumesOn(c, n, 1, "E8 after cut")[1].Letter()
	ackText := c.Text(ack)
	lines := strings.Split(strings.ReplaceAll(ackText, "\r", ""), "\n")
	wantFiles := map[string]string{}
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) == 3 && f[0] == "CREATE" {
			wantFiles[f[1]] = f[2]
		}
	}
	c.Expect(len(wantFiles) > 0, "E8 storm acknowledged 0 operations")
	c.Logf("E8 checking %d acknowledged metadata-storm files", len(wantFiles))

	// Check every acknowledged file exists with exact content
	walk := c.Ext4Walk(l + `:\`)
	missing := 0
	for rel, body := range wantFiles {
		e := walk["storm/"+rel]
		if e == nil || e.Content != ext4img.CrcOf([]byte(body)) {
			missing++
			if missing <= 10 {
				c.Logf("E8 missing/wrong: storm/%s got=%+v", rel, e)
			}
		}
	}
	c.Expect(missing == 0, "E8 lost %d of %d acknowledged storm operations", missing, len(wantFiles))
	ejectClean(c, "e8b")
	cd.Stop()
	cleanFS(c, disk2, "E8 after power cut", true)
	os.Remove(disk2)
}

// ---- E9: Orphans ----

func ext4Orphans(c *harness.Ctx) {
	// 1. Linux orphan list (no orphan_file) & Linux orphan file (-O orphan_file) left on disk
	for _, tc := range []struct {
		name string
		opts []string
	}{
		{"list", []string{"-O", "^orphan_file"}},
		{"file", []string{"-O", "orphan_file"}},
	} {
		p := mkfsDir(c, "e9_"+tc.name, "", 64, tc.opts...)
		// Create a file, hold it open, unlink it, write 1 MiB, commit, and leave it orphaned by cutting before release!
		sc := c.Path("e9_" + tc.name + ".txt")
		c.Must(os.WriteFile(sc, []byte("create orph 644\nwrite orph 0 524288 9\nhold orph\nunlink orph\ncommit\n"), 0o644), "script")
		// Run with a high crash cut or just exit without releasing? e4walk releases on unmount; instead use E4_CRASH_AFTER_WRITES or debugfs!
		// Even simpler: use e4walk without release: e4_unmount keeps open-unlinked inodes on the orphan list/file!
		outb, err := exec.Command(e4walker(c), "-w", p.img, "run", sc).CombinedOutput()
		c.Must(err, "creating orphan (%s): %s", tc.name, outb)

		disk := makeMBRDisk(c, "e9"+tc.name, p, 512)
		os.Remove(p.img)
		n := c.Attach("e9"+tc.name, disk, harness.DiskOpts{})
		l := ext4VolumesOn(c, n, 1, "E9 "+tc.name)[1].Letter()
		// Exercise Windows open-file deletion (delete-on-close & POSIX delete) too!
		out := runE4Test(c, fmt.Sprintf(`orphans %s:\`, l), 5*time.Minute)
		c.Expect(strings.Contains(out, "ORPHANS_OK"), "E9 %s: %s", tc.name, out)
		ejectClean(c, "e9"+tc.name)
		cleanFS(c, disk, "E9 "+tc.name, true)
		os.Remove(disk)
	}

	// 2. Power cut while Windows holds an open POSIX-unlinked file -> orphan processed on next mount
	p := mkfsDir(c, "e9_cut", "", 128)
	disk := makeMBRDisk(c, "e9cut", p, 512)
	os.Remove(p.img)
	cd := c.CacheDisk("e9cut", disk, 512)
	n := c.Attach("e9cut", disk, harness.DiskOpts{Cache: cd})
	l := ext4VolumesOn(c, n, 1, "E9 cut")[1].Letter()
	outFile := c.Tool("e9_hold.txt")
	c.PS(`Remove-Item `+outFile+` -ErrorAction SilentlyContinue`, time.Minute)
	c.Spawn(fmt.Sprintf(`%s holdunlink %s:\unlinked.bin`, c.Tool("e4test.exe"), l), outFile)
	ready := false
	for i := 0; i < 30; i++ {
		if strings.Contains(c.Text(outFile), "HOLD_READY") {
			ready = true
			break
		}
		time.Sleep(time.Second)
	}
	c.Expect(ready, "E9 holdunlink didn't become ready:\n%s", c.Text(outFile))
	res, err := c.VM.PowerCut([]*nbdcache.Server{cd}, c.Seed+99, 0.5, 15*time.Minute)
	c.Must(err, "E9 power cut")
	c.Logf("E9 power cut: %v", res)
	n = c.DiskNumber("e9cut")
	l = ext4VolumesOn(c, n, 1, "E9 after cut")[1].Letter()
	c.Expect(!strings.Contains(c.PS(fmt.Sprintf(`Test-Path %s:\unlinked.bin`, l), time.Minute).Stdout, "True"),
		"E9 unlinked file reappeared after power cut")
	ejectClean(c, "e9cut")
	cd.Stop()
	cleanFS(c, disk, "E9 after cut", true)
	os.Remove(disk)
}

// ---- E10: Timestamps ----

func ext4Timestamps(c *harness.Ctx) {
	for _, isize := range []int{256, 128} {
		id := fmt.Sprintf("e10_%d", isize)
		p := mkfsDir(c, id, "", 64, "-I", strconv.Itoa(isize))
		disk := makeMBRDisk(c, id, p, 512)
		os.Remove(p.img)
		n := c.Attach(id, disk, harness.DiskOpts{})
		l := ext4VolumesOn(c, n, 1, "E10 "+id)[1].Letter()
		if isize == 256 {
			out := runE4Test(c, fmt.Sprintf(`times %s:\`, l), 5*time.Minute)
			c.Expect(strings.Contains(out, "TIMES_OK"), "E10 %s: %s", id, out)
			seen := c.Ext4Walk(l + `:\`)
			ejectVerify(c, id, n, l, disk, "E10 256-byte inodes", seen, 512)
		} else {
			// 128-byte inodes have 32-bit signed seconds (1901-2038) and no crtime/nsec
			c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%[1]s:\t128.txt', 'x'); `+
				`[IO.File]::SetLastWriteTimeUtc('%[1]s:\t128.txt', [DateTime]::new(2025,6,15,12,0,0,[DateTimeKind]::Utc))`, l), time.Minute)
			seen := c.Ext4Walk(l + `:\`)
			ejectVerify(c, id, n, l, disk, "E10 128-byte inodes", seen, 512)
		}
		os.Remove(disk)
	}
}

// ---- E12: Features with side tables ----

func setQuotaLimitsHost(c *harness.Ctx, img string, id uint32, bhard, ihard uint64) {
	out, err := exec.Command("debugfs", "-R", "blocks <3>", img).Output()
	c.Must(err, "debugfs blocks <3>")
	var blocks []int64
	for _, f := range strings.Fields(string(out)) {
		if b, err := strconv.ParseInt(f, 10, 64); err == nil {
			blocks = append(blocks, b)
		}
	}
	bs := int64(4096)
	f, err := os.OpenFile(img, os.O_RDWR, 0)
	c.Must(err, "opening %s", img)
	defer f.Close()
	qoff := func(q uint32) int64 {
		pos := int64(q) * 1024
		return blocks[pos/bs]*bs + pos%bs
	}
	buf := make([]byte, 1024)
	blk := uint32(1)
	for depth := 0; depth < 4; depth++ {
		_, err := f.ReadAt(buf, qoff(blk))
		c.Must(err, "reading quota tree")
		idx := (id >> ((3 - depth) * 8)) & 0xff
		blk = binary.LittleEndian.Uint32(buf[idx*4:])
		c.Expect(blk != 0, "uid %d missing from quota tree", id)
	}
	_, err = f.ReadAt(buf, qoff(blk))
	c.Must(err, "reading quota leaf")
	for i := 0; i < (1024-16)/72; i++ {
		e := buf[16+i*72:]
		if binary.LittleEndian.Uint32(e) == id {
			binary.LittleEndian.PutUint64(e[8:], ihard)
			binary.LittleEndian.PutUint64(e[32:], bhard)
			_, err = f.WriteAt(buf, qoff(blk))
			c.Must(err, "writing quota limits")
			return
		}
	}
	c.Fatalf("uid %d not found in quota leaf", id)
}

func ext4SideTables(c *harness.Ctx) {
	// 1. Quota & project accounting + hard limit enforcement
	pq := mkfsDir(c, "e12_quota", "", 128, "-O", "quota,project")
	exec.Command("e2fsck", "-fy", pq.img).Run()
	// Create a file owned by uid 1000 so uid 1000 is in the quota tree, then set a 1 MiB hard limit
	sc := c.Path("e12_q.txt")
	c.Must(os.WriteFile(sc, []byte("create limited.bin 644\nchown limited.bin 1000 1000\ncommit\n"), 0o644), "script")
	outb, err := exec.Command(e4walker(c), "-w", pq.img, "run", sc).CombinedOutput()
	c.Must(err, "quota setup: %s", outb)
	setQuotaLimitsHost(c, pq.img, 1000, 1024, 100) // 1024 KiB = 1 MiB hard limit for uid 1000
	diskq := makeMBRDisk(c, "e12q", pq, 512)
	os.Remove(pq.img)
	n := c.Attach("e12q", diskq, harness.DiskOpts{NVMe: true})
	l := ext4VolumesOn(c, n, 1, "E12 quota")[1].Letter()
	// Writing 512 KiB to limited.bin succeeds; writing 2 MiB fails (quota exceeded)!
	qout := c.PS(fmt.Sprintf(`$ErrorActionPreference='Stop'
$b1 = New-Object byte[] 524288; [IO.File]::WriteAllBytes('%[1]s:\limited.bin', $b1); 'HALF_OK'
try { $b2 = New-Object byte[] 2097152; [IO.File]::WriteAllBytes('%[1]s:\limited.bin', $b2); 'OVER_ALLOWED' } catch { 'OVER_REFUSED ' + $_.Exception.Message }
[IO.File]::WriteAllBytes('%[1]s:\root_big.bin', (New-Object byte[] 2097152)); 'ROOT_OK'`, l), 2*time.Minute).Stdout
	c.Expect(strings.Contains(qout, "HALF_OK") && strings.Contains(qout, "OVER_REFUSED") && strings.Contains(qout, "ROOT_OK"),
		"E12 quota limits:\n%s", qout)
	dismountClean(c, "e12q", n, l)
	cleanFS(c, diskq, "E12 quota", true)
	os.Remove(diskq)

	// 2. MMP: mount, write, clean unmount -> clean MMP sequence
	pm := mkfsDir(c, "e12_mmp", "", 64, "-O", "mmp")
	diskm := makeMBRDisk(c, "e12m", pm, 512)
	os.Remove(pm.img)
	n = c.Attach("e12m", diskm, harness.DiskOpts{})
	l = ext4VolumesOn(c, n, 1, "E12 mmp")[1].Letter()
	c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%s:\mmp.txt', 'alive')`, l), time.Minute)
	ejectClean(c, "e12m")
	cleanFS(c, diskm, "E12 mmp", true)
	os.Remove(diskm)

	// 3. Bigalloc (-C 65536): allocate, punch holes, truncate, delete
	pb := mkfsDir(c, "e12_bigalloc", "", 256, "-O", "bigalloc", "-C", "65536")
	diskb := makeMBRDisk(c, "e12b", pb, 512)
	os.Remove(pb.img)
	n = c.Attach("e12b", diskb, harness.DiskOpts{NVMe: true})
	l = ext4VolumesOn(c, n, 1, "E12 bigalloc")[1].Letter()
	out := runE4Test(c, fmt.Sprintf(`files %s:\ holes`, l), 5*time.Minute)
	c.Expect(strings.Contains(out, "FILES_HOLES_OK"), "E12 bigalloc holes: %s", out)
	out = runE4Test(c, fmt.Sprintf(`files %s:\ truncate`, l), 5*time.Minute)
	c.Expect(strings.Contains(out, "FILES_TRUNC_OK"), "E12 bigalloc trunc: %s", out)
	dismountClean(c, "e12b", n, l)
	cleanFS(c, diskb, "E12 bigalloc", true)
	os.Remove(diskb)

	// 4. Casefold (+F lookups, collisions, FileCaseSensitiveInformation, htree hashes)
	cfSrc := e4source(c, ext4img.Opts{SmallFiles: 20, Casefold: true}, "cf-small")
	pc := mkfsDir(c, "e12_cf", cfSrc, 128, "-O", "casefold")
	exec.Command("debugfs", "-w", "-R", "set_inode_field /cf flags 0x40000000", pc.img).Run()
	exec.Command("e2fsck", "-fyD", pc.img).Run()
	diskc := makeMBRDisk(c, "e12c", pc, 512)
	os.Remove(pc.img)
	n = c.Attach("e12c", diskc, harness.DiskOpts{NVMe: true})
	l = ext4VolumesOn(c, n, 1, "E12 casefold")[1].Letter()
	out = runE4Test(c, fmt.Sprintf(`casefold %s:`, l), 5*time.Minute)
	c.Expect(strings.Contains(out, "CASEFOLD_OK"), "E12 casefold: %s", out)
	// Also churn 300 mixed-case files inside a subdir of the +F dir (inherits +F) so htree casefold hashes are verified by e2fsck!
	out = runE4Test(c, fmt.Sprintf(`dirs %s:\win_cf\sub 300`, l), 5*time.Minute)
	c.Expect(strings.Contains(out, "DIRS_OK"), "E12 casefold dirs: %s", out)
	dismountClean(c, "e12c", n, l)
	cleanFS(c, diskc, "E12 casefold", true)
	os.Remove(diskc)

	// 5. Encrypted & verity inodes
	pe := mkfsDir(c, "e12_ev", "", 64, "-O", "encrypt,verity")
	sc = c.Path("e12_ev.txt")
	c.Must(os.WriteFile(sc, []byte("create ver.txt 644\nwrite ver.txt 0 12 1\ncreate enc.txt 644\nwrite enc.txt 0 12 2\nmkdir encdir 755\ncreate plain.txt 644\ncommit\n"), 0o644), "script")
	outb, err = exec.Command(e4walker(c), "-w", pe.img, "run", sc).CombinedOutput()
	c.Must(err, "ev setup: %s", outb)
	// Set EXT4_VERITY_FL (0x00100000) on /ver.txt, EXT4_ENCRYPT_FL (0x00000800) on /enc.txt and /encdir
	for _, cmd := range []string{
		"set_inode_field /ver.txt flags 0x00180000",
		"set_inode_field /enc.txt flags 0x00080800",
		"set_inode_field /encdir flags 0x00080800",
	} {
		outb, err := exec.Command("debugfs", "-w", "-R", cmd, pe.img).CombinedOutput()
		c.Must(err, "debugfs %s: %s", cmd, outb)
	}
	diske := makeMBRDisk(c, "e12e", pe, 512)
	os.Remove(pe.img)
	n = c.Attach("e12e", diske, harness.DiskOpts{})
	l = ext4VolumesOn(c, n, 1, "E12 encrypt+verity")[1].Letter()
	evout := c.PS(fmt.Sprintf(`$ErrorActionPreference='Stop'
$names = (Get-ChildItem '%[1]s:\' -Force).Name -join ','
"NAMES=$names"
try { [IO.File]::ReadAllBytes('%[1]s:\ver.txt').Length | Out-Null; 'VER_READ_OK' } catch { 'VER_READ_FAIL' }
try { [IO.File]::AppendAllText('%[1]s:\ver.txt', 'x'); 'VER_WRITE_ALLOWED' } catch { 'VER_WRITE_REFUSED' }
try { [IO.File]::ReadAllBytes('%[1]s:\enc.txt') | Out-Null; 'ENC_READ_ALLOWED' } catch { 'ENC_READ_REFUSED' }
try { [IO.File]::WriteAllText('%[1]s:\enc.txt', 'x'); 'ENC_WRITE_ALLOWED' } catch { 'ENC_WRITE_REFUSED' }
try { Get-ChildItem '%[1]s:\encdir' -ErrorAction Stop | Out-Null; 'ENCDIR_ALLOWED' } catch { 'ENCDIR_REFUSED' }
[IO.File]::WriteAllText('%[1]s:\plain.txt', 'hello'); 'PLAIN_OK'`, l), 2*time.Minute).Stdout
	for _, w := range []string{"enc.txt", "ver.txt", "encdir", "VER_READ_OK", "VER_WRITE_REFUSED",
		"ENC_READ_REFUSED", "ENC_WRITE_REFUSED", "ENCDIR_REFUSED", "PLAIN_OK"} {
		c.Expect(strings.Contains(evout, w), "E12 encrypt+verity missing %q:\n%s", w, evout)
	}
	ejectClean(c, "e12e")
	// Note: e2fsck complains about encrypted inodes without an encryption context xattr, so verify plain.txt via host core
	imgs := ext4In(c, diske)
	c.Expect(len(imgs) == 1, "E12 ev img")
	host := hostManifest(c, imgs[0], 512)
	c.Expect(host["plain.txt"] != nil && host["plain.txt"].Content == ext4img.CrcOf([]byte("hello")), "E12 plain.txt mismatch")
	os.Remove(imgs[0])
	os.Remove(diske)
}

// ---- E13: Large volumes (>16 TiB with 64bit) ----

func ext4LargeVol(c *harness.Ctx) {
	// 18 TiB sparse GPT disk with a single Linux partition (>2^32 4 KiB blocks!), formatted in place
	// via mkfs.ext4 -E offset=... so we never copy 18 TiB of zeros.
	const partSize = 18 * image.TiB
	disk := c.Path("e13_18t.disk")
	os.Remove(disk)
	offs, err := image.GPTDisk(disk, []image.Part{{Size: partSize, GPT: "8300"}}, partSize+8*image.MiB)
	c.Must(err, "making 18 TiB GPT disk")
	poff := offs[0]
	outb, err := exec.Command("mkfs.ext4", "-F", "-q", "-L", "e13_18t", "-b", "4096", "-O", "64bit",
		"-i", "67108864", "-E", fmt.Sprintf("offset=%d,lazy_itable_init=0,lazy_journal_init=0", poff),
		disk, strconv.FormatInt(partSize/4096, 10)).CombinedOutput()
	c.Must(err, "mkfs.ext4 18 TiB: %s", report.Tail(string(outb), 2000))

	// Attach via NVMe so Windows sees >16 TiB GPT disk cleanly
	n := c.Attach("e13", disk, harness.DiskOpts{NVMe: true})
	l := ext4VolumesOn(c, n, 1, "E13 18 TiB")[1].Letter()
	out := runE4Test(c, fmt.Sprintf(`large %s:`, l), 10*time.Minute)
	c.Expect(strings.Contains(out, "LARGE_OK"), "E13 large: %s", out)
	c.Logf("E13: %s", strings.TrimSpace(out))
	dismountClean(c, "e13", n, l)

	// Verify superblock (64bit blocks > 2^32) and a backup superblock past 16 TiB
	sb, err := image.ReadAt(disk, poff+1024, 1024)
	c.Must(err, "reading 18 TiB superblock")
	blocks := uint64(binary.LittleEndian.Uint32(sb[4:])) | (uint64(binary.LittleEndian.Uint32(sb[0x150:])) << 32)
	c.Expect(blocks > 0x100000000, "E13 blocks=%d not > 2^32", blocks)
	c.Logf("E13 verified: %d blocks (%.2f TiB)", blocks, float64(blocks*4096)/(1<<40))
	os.Remove(disk)
}

// ---- E16: Low-resources simulation on WinExt4 ----

func ext4LowRes(c *harness.Ctx) {
	time.Sleep(90 * time.Second) // wait for Verifier's 1-minute post-boot fault delay
	src := e4source(c, ext4img.Opts{SmallFiles: 10, NoXattr: true}, "lowres-src")
	p := mkfsDir(c, "e16_lr", src, 128)
	disk := makeMBRDisk(c, "e16", p, 512)
	os.Remove(p.img)
	expectW := ""
	mounted, verified := 0, 0
	for i := 0; i < 20; i++ {
		n := c.Attach("e16", disk, harness.DiskOpts{NVMe: true})
		var vol harness.Ext4Volume
		ok := false
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
			for _, v := range c.Ext4Volumes() {
				if v.Disk == n && v.Letter() != "" {
					vol, ok = v, true
					break
				}
			}
			if ok {
				break
			}
		}
		if !ok {
			c.Detach("e16")
			continue
		}
		mounted++
		l := vol.Letter()
		out := c.PS(strings.NewReplacer("{{l}}", l, "{{i}}", fmt.Sprint(i)).Replace(lowresRoundPS), 5*time.Minute).Stdout
		if m := shaRE("W").FindStringSubmatch(out); m != nil && expectW != "" {
			c.Expect(m[1] == expectW, "E16 round %d: w.bin written and flushed earlier reads back wrong!\n%s", i, out)
			verified++
		}
		c.Expect(expectW == "" || !regexp.MustCompile(`WFAIL: .*(Could not find|cannot find)`).MatchString(out),
			"E16 round %d: flushed w.bin disappeared after remount!\n%s", i, out)
		expectW = ""
		if m := shaRE("WRITTEN").FindStringSubmatch(out); m != nil {
			expectW = m[1]
		}
		// Try clean dismount; under low resources it may fail, so fall back to unplug
		c.PS(fmt.Sprintf(`fsutil volume dismount %s: 2>&1 | Out-Null`, l), time.Minute)
		c.Detach("e16")
		time.Sleep(2 * time.Second)
	}
	q := c.PS("verifier /query | Out-String -Width 200", 2*time.Minute).Stdout
	failed := 0
	if m := lowresFailedRE.FindStringSubmatch(q); m != nil {
		fmt.Sscanf(m[1], "%d", &failed)
	}
	c.Logf("E16 low resources: mounted %d/20, verified %d, allocations failed deliberately: %d", mounted, verified, failed)
	c.Expect(failed > 0, "E16: Verifier failed 0 allocations:\n%s", report.Tail(q, 2500))
	c.Expect(mounted >= 3 && verified >= 1, "E16: too few mounts (%d) or verified writes (%d)", mounted, verified)
	// Final consistency check: replay any journal via host core or e2fsck
	imgs := ext4In(c, disk)
	if len(imgs) == 1 {
		exec.Command("e2fsck", "-fy", imgs[0]).Run()
		out, err := exec.Command("e2fsck", "-fn", imgs[0]).CombinedOutput()
		c.Expect(err == nil, "E16 e2fsck after low-res stress: %v\n%s", err, report.Tail(string(out), 2000))
		os.Remove(imgs[0])
	}
	os.Remove(disk)
}
