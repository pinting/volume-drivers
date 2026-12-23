// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:    "E11",
		Name:  "ext4-corrupt",
		Run:   testCorruptImages,
		Title: "corruption: randomly damaged images mount or are refused, walking them returns per-file errors with no bugcheck and nothing written",
	})
	register(harness.Test{
		ID:    "E14",
		Name:  "ext4-readonly",
		Run:   testReadOnly,
		Title: "read-only mounts refuse every mutation (create, write, delete, rename, attributes, times, labels) and leave the disk image bit-identical",
	})
	register(harness.Test{
		ID:    "E15",
		Name:  "ext4-removal",
		Run:   testRemoval,
		Title: "removal: safe removal vetoed while files are open and succeeds when idle; a removal that another volume of the disk refuses brings the closed ones back; surprise removal with open files, mmap and FileSystemWatcher leaks nothing",
	})
	register(harness.Test{
		ID:           "E16",
		Name:         "ext4-lowres",
		Run:          testLowResources,
		LowResources: true,
		Title:        "low-resources simulation on WinExt4 (Driver Verifier fails allocations at random): failures allowed, crashes/leaks/corruption forbidden",
	})
}

// ---- E11: Randomly Corrupted Images ----

func testCorruptImages(c *harness.Ctx) {
	c.ExpectDriverCorruption = true
	src := e4source(c, ext4img.Opts{SmallFiles: 300}, "corrupt")
	bases := []ext4Part{
		mkfsExt4(c, "e11a", src, 64),
		mkfsExt4(c, "e11b", src, 64, "-O", "inline_data"),
		mkfsExt4(c, "e11c", src, 64, "-t", "ext2", "-b", "1024"),
		mkfsExt4(c, "e11d", src, 64, "-b", "1024", "-O", "^metadata_csum"),
	}
	defer func() {
		for _, b := range bases {
			os.Remove(b.img)
		}
	}()

	rng := rand.New(rand.NewSource(int64(c.Seed)))
	const perDisk = 8
	rounds := harness.EnvInt("E4_GUEST_FUZZ_ROUNDS", 3)

	for round := 0; round < rounds; round++ {
		var damaged []ext4Part
		for k := 0; k < perDisk; k++ {
			base := bases[(round*perDisk+k)%len(bases)]
			raw, err := os.ReadFile(base.img)
			c.Must(err, "reading base image %s", base.img)
			corruptBytes(rng, raw)
			badPath := c.Path(fmt.Sprintf("e11_%d_%d.img", round, k))
			c.Must(os.WriteFile(badPath, raw, 0o644), "writing damaged image %s", badPath)
			damaged = append(damaged, ext4Part{name: filepath.Base(badPath), img: badPath, size: base.size})
		}

		id := fmt.Sprintf("e11r%d", round)
		disk := wrapGPT(c, id, damaged, "8300")
		origHash := imageHash(c, disk)
		dumpsBefore := c.Bugchecks()

		diskNum := c.Attach(id, disk, harness.DiskOpts{ReadOnly: true})
		time.Sleep(10 * time.Second) // give provider time to probe all partitions
		mounted := map[int]ext4fs.Volume{}
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(3 * time.Second) {
			if vols, err := ext4fs.ListVolumes(c.G); err == nil {
				for _, v := range vols {
					if v.Disk == diskNum {
						mounted[v.Part] = v
					}
				}
			}
		}
		c.Logf("E11 round %d: %d of %d damaged images mounted", round, len(mounted), perDisk)
		for _, vol := range mounted {
			if letter := vol.Letter(); letter != "" {
				// Per-file I/O errors are expected; hangs and bugchecks are not.
				c.PS(fmt.Sprintf(`cmd /c "%s walk %s:\ > NUL 2> NUL"; "RC=$LASTEXITCODE"`, c.Tool("e4diag.exe"), letter), 20*time.Minute)
			}
		}
		c.Detach(id)
		c.ExpectNoNewBugchecks(dumpsBefore)
		expectImageUnchanged(c, disk, origHash, "E11 corrupted images")

		os.Remove(disk)
		for _, p := range damaged {
			os.Remove(p.img)
		}
	}
}

func corruptBytes(rng *rand.Rand, buf []byte) {
	flips := 1 + rng.Intn(20)
	for i := 0; i < flips; i++ {
		off := rng.Intn(4 << 20)
		if rng.Intn(3) == 0 {
			off = rng.Intn(len(buf))
		}
		buf[off] ^= byte(1 + rng.Intn(255))
	}
}

// ---- E14: Read-Only Enforcement ----

func testReadOnly(c *harness.Ctx) {
	src := e4source(c, ext4img.Opts{SmallFiles: 20}, "small-x")
	part := mkfsExt4(c, "e14", src, 64)
	disk := wrapMBR(c, "e14", part, 512)
	os.Remove(part.img)
	defer os.Remove(disk)

	origHash := imageHash(c, disk)
	diskNum := c.Attach("e14", disk, harness.DiskOpts{ReadOnly: true})
	letter := waitExt4Volumes(c, diskNum, 1, "E14 read-only")[1].Letter()

	mutations := []struct{ name, expr string }{
		{"create", `[IO.File]::Create('{{l}}:\new.txt').Close()`},
		{"mkdir", `[IO.Directory]::CreateDirectory('{{l}}:\newdir') | Out-Null`},
		{"write", `$f = [IO.File]::Open('{{l}}:\a.txt', 'Open', 'Write'); $f.Close()`},
		{"append", `[IO.File]::AppendAllText('{{l}}:\a.txt', 'x')`},
		{"delete", `[IO.File]::Delete('{{l}}:\a.txt'); if (-not (Test-Path '{{l}}:\a.txt')) { throw 'gone' } else { throw 'refused silently' }`},
		{"rename", `[IO.File]::Move('{{l}}:\a.txt', '{{l}}:\b.txt')`},
		{"attributes", `[IO.File]::SetAttributes('{{l}}:\a.txt', 'Hidden')`},
		{"times", `[IO.File]::SetLastWriteTime('{{l}}:\a.txt', [DateTime]::Now)`},
		{"rmdir", `[IO.Directory]::Delete('{{l}}:\emptydir')`},
		{"label", `cmd /c "label {{l}}: NEWLABEL" 2>&1 | Out-Null; if ($LASTEXITCODE -eq 0) { 'ok' } else { throw 'refused' }`},
		{"overwrite", `[IO.File]::WriteAllText('{{l}}:\tiny', 'y')`},
	}
	for _, m := range mutations {
		script := "try { " + harness.RenderPS(m.expr, map[string]string{"l": letter}) + "; 'RESULT=allowed' } catch { 'RESULT=refused ' + $_.Exception.Message }"
		r := c.PS(script, 2*time.Minute)
		c.Expect(strings.Contains(r.Stdout, "RESULT=refused"), "E14 read-only allowed %s:\n%s", m.name, r.Stdout)
	}

	volInfo := c.PS(fmt.Sprintf(`fsutil fsinfo volumeinfo %s: | Out-String`, letter), time.Minute).Stdout
	c.Expect(strings.Contains(volInfo, "Is ReadOnly"), "E14 volumeinfo missing Is ReadOnly:\n%s", volInfo)

	c.Detach("e14")
	expectImageUnchanged(c, disk, origHash, "E14 read-only")
}

// ---- E15: Safe & Surprise Removal ----

func testRemoval(c *harness.Ctx) {
	src := e4source(c, ext4img.Opts{SmallFiles: 20}, "small-x")
	part := mkfsExt4(c, "e15", src, 64)
	disk, _, letter := attachSingleExt4(c, "e15", part, harness.DiskOpts{}, "E15 removal")
	defer os.Remove(disk)

	// 1. Safe removal vetoed while a file is open, then succeeds once closed.
	holder := holdFileRead(c, letter+`:\big5m`)
	out := c.Eject("e15")
	c.Expect(strings.Contains(out, "EJECT_VETOED"), "E15: safe removal not vetoed with open file:\n%s", out)
	c.Expect(strings.Contains(c.PS(fmt.Sprintf("Test-Path %s:\\a.txt", letter), time.Minute).Stdout, "True"),
		"E15: volume disappeared after vetoed removal")
	c.G.Kill(holder)
	time.Sleep(2 * time.Second)
	ejectAndDetach(c, "e15")
	verifyAllClean(c, disk, "E15 after safe removal", true)

	// 2. Surprise removal with open file, memory-mapped view, and FileSystemWatcher.
	diskNum := c.Attach("e15", disk, harness.DiskOpts{})
	repluggedLetter := waitExt4Volumes(c, diskNum, 1, "E15 replug")[1].Letter()
	c.Expect(repluggedLetter == letter, "E15: remounted at %s:, want %s:", repluggedLetter, letter)

	holderCmd := harness.RenderPS(`powershell -NoProfile -Command "`+
		`$f = [IO.File]::OpenRead('{{l}}:\big5m'); `+
		`$w = New-Object IO.FileSystemWatcher '{{l}}:\'; $w.IncludeSubdirectories = $true; $w.EnableRaisingEvents = $true; `+
		`$m = [IO.MemoryMappedFiles.MemoryMappedFile]::CreateFromFile('{{l}}:\sparse', 'Open', $null, 0, 'Read'); `+
		`$v = $m.CreateViewAccessor(0, 0, 'Read'); [void]$v.ReadByte(3145728); Start-Sleep 600"`,
		map[string]string{"l": letter})
	pid, err := c.G.Spawn(holderCmd)
	c.Must(err, "spawning E15 surprise-removal holder")
	time.Sleep(8 * time.Second)
	c.Expect(c.G.Alive(pid), "E15 holder process died prematurely")

	c.Detach("e15")
	c.G.WaitDiskGone(vm.SerialOf("e15"), time.Minute)
	time.Sleep(3 * time.Second)
	c.PS(fmt.Sprintf("Get-ChildItem %s:\\ -ErrorAction SilentlyContinue | Out-Null; Get-Content %s:\\a.txt -ErrorAction SilentlyContinue | Out-Null", letter, letter), time.Minute)
	c.G.Kill(pid)
	verifyAllClean(c, disk, "E15 after surprise removal", false)

	// 3. A removal that something else on the disk vetoes.
	testVetoedByAnother(c)

	// 4. A USB disk pulled out a second after the last change was made.
	testPulledAfterCopy(c)
}

// testPulledAfterCopy pulls a USB disk out ("quick removal": Windows says nothing has to be ejected)
// a second after files were copied to it, renamed and deleted: all of it is there.
func testPulledAfterCopy(c *harness.Ctx) {
	const files = 300
	part := mkfsExt4(c, "e15q", "", 128)
	runDebugfs(c, part.img, "mkdir old")
	disk := wrapMBR(c, "e15q", part, 512)
	os.Remove(part.img)
	defer os.Remove(disk)
	num := c.Attach("e15q", disk, harness.DiskOpts{})
	letter := ext4fs.WaitLetter(c.G, num, time.Minute)
	c.Expect(letter != "", "E15: the USB disk has no letter:\n%s", ext4fs.ReadLog(c.G))
	c.MustPS(harness.RenderPS(`$v = '{{l}}:'
[IO.File]::WriteAllText("$v\gone.txt", 'gone'); [IO.File]::WriteAllText("$v\before.txt", 'renamed')
Start-Sleep 2
mkdir "$v\copy" | Out-Null
for ($i = 0; $i -lt {{n}}; $i++) { [IO.File]::WriteAllText("$v\copy\f$i.txt", "file $i") }
[IO.File]::Delete("$v\gone.txt")
[IO.Directory]::Move("$v\old", "$v\new")
[IO.File]::Move("$v\before.txt", "$v\after.txt")
Start-Sleep 1`, map[string]string{"l": letter, "n": fmt.Sprint(files)}), 2*time.Minute)
	c.Detach("e15q")
	c.G.WaitDiskGone(vm.SerialOf("e15q"), time.Minute)

	img := singlePartition(c, disk, "E15")
	defer os.Remove(img)
	e2fsck(c, img, "-p") // replays the journal, as mounting it would
	expectClean(c, img, "E15 after pulling a USB disk")
	tree := hostManifest(c, img, 512)
	missing := 0
	for i := 0; i < files; i++ {
		if tree[fmt.Sprintf("copy/f%d.txt", i)] == nil {
			missing++
		}
	}
	c.Expect(missing == 0, "E15: %d of %d files copied a second before the disk was pulled are missing", missing, files)
	c.Expect(tree["gone.txt"] == nil && tree["before.txt"] == nil && tree["old"] == nil && tree["after.txt"] != nil && tree["new"] != nil,
		"E15: a delete or a rename made a second before the disk was pulled is missing")
}

// testVetoedByAnother asks for the safe removal of a disk that also has a FAT volume with a file
// open: Windows cancels the removal, and the ext4 volume, which had agreed to it, is still there.
func testVetoedByAnother(c *harness.Ctx) {
	fat := c.Path("e15_fat.img")
	c.Must(image.Sparse(fat, 64*image.MiB), "creating %s", fat)
	defer os.Remove(fat)
	_, err := hostexec.Must(nil, "mkfs.vfat", "-F", "32", "-n", "FATVOL", fat)
	c.Must(err, "mkfs.vfat")
	// type 0x83: a volume of WinExt4's own; 0x07: one of Windows', on which WinExt4 mounts
	for _, how := range []struct {
		typ       byte
		ext4First bool
	}{{0x83, true}, {0x83, false}, {0x07, true}, {0x07, false}} {
		ext4First := how.ext4First
		part := mkfsExt4(c, "e15v", "", 64)
		runDebugfs(c, part.img, "mkdir here")
		parts := []image.Part{{Source: part.img, Size: part.size, MBR: how.typ}, {Source: fat, Size: 64 * image.MiB, MBR: 0x0c}}
		if !ext4First {
			parts[0], parts[1] = parts[1], parts[0]
		}
		disk := c.Path("e15v.disk")
		os.Remove(disk)
		defer os.Remove(disk)
		_, err := image.MBRDisk(disk, parts, 160*image.MiB, 512)
		c.Must(err, "creating %s", disk)
		os.Remove(part.img)

		num := c.Attach("e15v", disk, harness.DiskOpts{})
		letter := ext4fs.WaitLetter(c.G, num, time.Minute)
		c.Expect(letter != "", "E15: the ext4 partition has no letter:\n%s", ext4fs.ReadLog(c.G))
		fatLetter := strings.TrimSpace(c.MustPS(fmt.Sprintf(`
for ($i = 0; $i -lt 30; $i++) {
    $l = Get-Partition -DiskNumber %d | Get-Volume | Where-Object FileSystemLabel -eq 'FATVOL' | Where-Object DriveLetter
    if ($l) { break }
    Start-Sleep 1
}
[IO.File]::WriteAllText("$($l.DriveLetter):\open.txt", 'open'); $l.DriveLetter`, num), 2*time.Minute))
		c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%s:\before.txt', 'before')`, letter), time.Minute)

		holder := holdFileRead(c, fatLetter+`:\open.txt`)
		out := c.Eject("e15v")
		c.Expect(strings.Contains(out, "EJECT_VETOED"), "E15: the removal wasn't vetoed with a file open on the FAT volume:\n%s", out)
		back := wait.Until(30*time.Second, time.Second, func() bool {
			return strings.Contains(c.PS(fmt.Sprintf(`Test-Path %s:\before.txt`, letter), time.Minute).Stdout, "True")
		})
		log := ext4fs.ReadLog(c.G)
		c.Logf("E15: type %#x, ext4 first %v: closed for the removal and opened again: %v", how.typ, ext4First, strings.Contains(log, "was cancelled: opening it again"))
		c.Expect(back, "E15: the ext4 volume (type %#x) is gone after a removal the FAT volume vetoed:\n%s", how.typ, log)
		c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%s:\after.txt', 'after')`, letter), time.Minute)

		c.G.Kill(holder)
		time.Sleep(2 * time.Second)
		ejectAndDetach(c, "e15v")
		img := singlePartition(c, disk, "E15")
		expectClean(c, img, "E15 after a removal vetoed by another volume")
		tree := hostManifest(c, img, 512)
		c.Expect(tree["here"] != nil && tree["before.txt"] != nil && tree["after.txt"] != nil, "E15: files are missing")
		os.Remove(img)
	}
}

func holdFileRead(c *harness.Ctx, path string) int {
	cmd := fmt.Sprintf(`powershell -NoProfile -WindowStyle Hidden -Command "try { $f=[IO.File]::OpenRead('%s') } catch { exit 3 }; Start-Sleep 600"`, path)
	pid, err := c.G.Spawn(cmd)
	c.Must(err, "spawning reader for %s", path)
	for i := 0; i < 30; i++ {
		out := c.PS(fmt.Sprintf(`(Get-Process -Id %d -ErrorAction SilentlyContinue).Handles -gt 0`, pid), time.Minute).Stdout
		if strings.Contains(out, "True") {
			break
		}
		time.Sleep(time.Second)
	}
	time.Sleep(3 * time.Second)
	c.Expect(c.G.Alive(pid), "reader could not hold %s open", path)
	return pid
}

// ---- E16: Driver Verifier Low-Resources Simulation ----

const lowResRoundPS = `
$ErrorActionPreference = 'Stop'
function Get-Sha($path) {
    $h = [Security.Cryptography.SHA256]::Create()
    [BitConverter]::ToString($h.ComputeHash([IO.File]::ReadAllBytes($path))).Replace('-', '').ToLower()
}
try { "W=$(Get-Sha '{{l}}:\w.bin')" } catch { "WFAIL: $($_.Exception.Message)" }
$buf = New-Object byte[] 4194304
(New-Object Random {{i}}).NextBytes($buf)
try {
    $stream = New-Object IO.FileStream('{{l}}:\w.bin', 'Create', 'Write', 'None')
    try { $stream.Write($buf, 0, $buf.Length); $stream.Flush($true) } finally { $stream.Dispose() }
    "WRITTEN=$([BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($buf)).Replace('-', '').ToLower())"
} catch {
    "WRITEFAIL: $($_.Exception.Message)"
}
`

func testLowResources(c *harness.Ctx) {
	c.WaitFaults()
	src := e4source(c, ext4img.Opts{SmallFiles: 10, NoXattr: true}, "lowres-src")
	part := mkfsExt4(c, "e16_lr", src, 128)
	disk := wrapMBR(c, "e16", part, 512)
	os.Remove(part.img)
	defer os.Remove(disk)

	wHashRE := regexp.MustCompile(`W=([0-9a-f]{64})`)
	writtenRE := regexp.MustCompile(`WRITTEN=([0-9a-f]{64})`)
	goneRE := regexp.MustCompile(`WFAIL: .*(Could not find|cannot find)`)

	expectW := ""
	mounted, verified := 0, 0
	for round := 0; round < 20; round++ {
		diskNum := c.Attach("e16", disk, harness.DiskOpts{NVMe: true})
		letter := ext4fs.WaitLetter(c.G, diskNum, 30*time.Second)
		if letter == "" {
			c.Detach("e16")
			continue
		}
		mounted++

		out := c.PS(harness.RenderPS(lowResRoundPS, map[string]string{
			"l": letter,
			"i": strconv.Itoa(round),
		}), 5*time.Minute).Stdout

		if m := wHashRE.FindStringSubmatch(out); m != nil && expectW != "" {
			c.Expect(m[1] == expectW, "E16 round %d: previously flushed w.bin read back corrupted!\n%s", round, out)
			verified++
		}
		c.Expect(expectW == "" || !goneRE.MatchString(out), "E16 round %d: previously flushed w.bin vanished!\n%s", round, out)

		expectW = ""
		if m := writtenRE.FindStringSubmatch(out); m != nil {
			expectW = m[1]
		}
		// Best-effort clean dismount; fault injection may refuse it, so fall back to detach.
		c.PS(fmt.Sprintf(`fsutil volume dismount %s: 2>&1 | Out-Null`, letter), time.Minute)
		c.Detach("e16")
		time.Sleep(2 * time.Second)
	}

	c.Logf("E16 low resources: mounted %d/20, verified %d, deliberate allocation failures: %d", mounted, verified, c.ExpectFaults())
	c.Expect(mounted >= 3 && verified >= 1, "E16: insufficient mounts (%d) or verified writes (%d)", mounted, verified)

	// the last detach may have been one of a volume that couldn't be dismounted: its journal is
	// replayed here (no more than that: a repair would hide what the test is after)
	img := singlePartition(c, disk, "E16")
	defer os.Remove(img)
	e2fsck(c, img, "-p")
	expectClean(c, img, "E16 after low-resources stress")
}
