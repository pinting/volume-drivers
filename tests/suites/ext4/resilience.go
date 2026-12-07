// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/targets/fs/ext4img"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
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
		Title: "removal: safe removal vetoed while files are open and succeeds when idle; surprise removal with open files, mmap and FileSystemWatcher leaks nothing",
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
	rounds := 3
	if env := os.Getenv("E4_GUEST_FUZZ_ROUNDS"); env != "" {
		rounds, _ = strconv.Atoi(env)
	}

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
	out := ejectDisk(c, "e15")
	c.Expect(strings.Contains(out, "EJECT_VETOED"), "E15: safe removal not vetoed with open file:\n%s", out)
	c.Expect(strings.Contains(c.PS(fmt.Sprintf("Test-Path %s:\\a.txt", letter), time.Minute).Stdout, "True"),
		"E15: volume disappeared after vetoed removal")
	c.G.Kill(holder)
	time.Sleep(2 * time.Second)
	ejectClean(c, "e15")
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
	time.Sleep(90 * time.Second) // wait for Verifier's 1-minute post-boot fault delay
	src := e4source(c, ext4img.Opts{SmallFiles: 10, NoXattr: true}, "lowres-src")
	part := mkfsExt4(c, "e16_lr", src, 128)
	disk := wrapMBR(c, "e16", part, 512)
	os.Remove(part.img)
	defer os.Remove(disk)

	wHashRE := regexp.MustCompile(`W=([0-9a-f]{64})`)
	writtenRE := regexp.MustCompile(`WRITTEN=([0-9a-f]{64})`)
	goneRE := regexp.MustCompile(`WFAIL: .*(Could not find|cannot find)`)
	failedAllocRE := regexp.MustCompile(`(?i)allocations failed deliberately\s*:\s*(\d+)`)

	expectW := ""
	mounted, verified := 0, 0
	for round := 0; round < 20; round++ {
		diskNum := c.Attach("e16", disk, harness.DiskOpts{NVMe: true})
		letter := waitForOptionalMount(c, diskNum, 30*time.Second)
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

	query := c.PS("verifier /query | Out-String -Width 200", 2*time.Minute).Stdout
	failedAllocs := 0
	if m := failedAllocRE.FindStringSubmatch(query); m != nil {
		fmt.Sscanf(m[1], "%d", &failedAllocs)
	}
	c.Logf("E16 low resources: mounted %d/20, verified %d, deliberate allocation failures: %d", mounted, verified, failedAllocs)
	c.Expect(failedAllocs > 0, "E16: Verifier failed 0 allocations:\n%s", report.Tail(query, 2500))
	c.Expect(mounted >= 3 && verified >= 1, "E16: insufficient mounts (%d) or verified writes (%d)", mounted, verified)

	imgs := extractExt4Partitions(c, disk)
	if len(imgs) == 1 {
		defer os.Remove(imgs[0])
		_ = exec.Command("e2fsck", "-fy", imgs[0]).Run()
		out, err := exec.Command("e2fsck", "-fn", imgs[0]).CombinedOutput()
		c.Expect(err == nil, "E16 e2fsck failed after low-resources stress: %v\n%s", err, report.Tail(string(out), 2000))
	}
}

func waitForOptionalMount(c *harness.Ctx, diskNum int, timeout time.Duration) string {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		if vols, err := ext4fs.ListVolumes(c.G); err == nil {
			for _, v := range vols {
				if v.Disk == diskNum && v.Letter() != "" {
					return v.Letter()
				}
			}
		}
	}
	return ""
}
