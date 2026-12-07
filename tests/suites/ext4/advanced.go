// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/targets/fs/ext4img"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
)

func init() {
	register(harness.Test{
		ID:    "E12",
		Name:  "ext4-sidetables",
		Run:   testSideTables,
		Title: "features with side tables: quota/project accounting and hard limits, MMP, bigalloc, casefold (+F lookups, htree, FileCaseSensitiveInformation), encrypted and verity inodes",
	})
	register(harness.Test{
		ID:    "E13",
		Name:  "ext4-largevol",
		Run:   testLargeVolume,
		Title: "large volumes: 18 TiB sparse GPT disk with 64bit (>2^32 4 KiB blocks), structures and reads/writes verified past 16 TiB",
	})
}

// ---- E12: Features With Side Tables ----

func testSideTables(c *harness.Ctx) {
	testQuotaHardLimits(c)
	testMMPCleanUnmount(c)
	testBigallocFiles(c)
	testCasefoldDirs(c)
	testEncryptAndVerityInodes(c)
}

const quotaLimitsPS = `
$ErrorActionPreference = 'Stop'
$half = New-Object byte[] 524288
[IO.File]::WriteAllBytes('{{l}}:\limited.bin', $half)
'HALF_OK'
try {
    $over = New-Object byte[] 2097152
    [IO.File]::WriteAllBytes('{{l}}:\limited.bin', $over)
    'OVER_ALLOWED'
} catch {
    'OVER_REFUSED ' + $_.Exception.Message
}
[IO.File]::WriteAllBytes('{{l}}:\root_big.bin', (New-Object byte[] 2097152))
'ROOT_OK'
`

func testQuotaHardLimits(c *harness.Ctx) {
	part := mkfsExt4(c, "e12_quota", "", 128, "-O", "quota,project")
	_ = exec.Command("e2fsck", "-fy", part.img).Run()
	runHostWalkScript(c, part.img, "e12_q", "create limited.bin 644\nchown limited.bin 1000 1000\ncommit\n")
	setQuotaLimitsOnHost(c, part.img, 1000, 1024, 100) // 1 MiB block hard limit for uid 1000

	disk, diskNum, letter := attachSingleExt4(c, "e12q", part, harness.DiskOpts{NVMe: true}, "E12 quota")
	defer os.Remove(disk)

	out := c.PS(harness.RenderPS(quotaLimitsPS, map[string]string{"l": letter}), 2*time.Minute).Stdout
	c.Expect(strings.Contains(out, "HALF_OK") && strings.Contains(out, "OVER_REFUSED") && strings.Contains(out, "ROOT_OK"),
		"E12 quota limits:\n%s", out)

	dismountAndDetach(c, "e12q", diskNum, letter)
	verifyAllClean(c, disk, "E12 quota", true)
}

func setQuotaLimitsOnHost(c *harness.Ctx, img string, uid uint32, blockHardKiB, inodeHard uint64) {
	out, err := exec.Command("debugfs", "-R", "blocks <3>", img).Output()
	c.Must(err, "debugfs blocks <3>")
	var blocks []int64
	for _, field := range strings.Fields(string(out)) {
		if b, err := strconv.ParseInt(field, 10, 64); err == nil {
			blocks = append(blocks, b)
		}
	}
	const blockSize = int64(4096)
	f, err := os.OpenFile(img, os.O_RDWR, 0)
	c.Must(err, "opening %s for quota edit", img)
	defer f.Close()

	qoff := func(qblk uint32) int64 {
		pos := int64(qblk) * 1024
		return blocks[pos/blockSize]*blockSize + pos%blockSize
	}

	buf := make([]byte, 1024)
	blk := uint32(1)
	for depth := 0; depth < 4; depth++ {
		_, err := f.ReadAt(buf, qoff(blk))
		c.Must(err, "reading quota tree block")
		idx := (uid >> ((3 - depth) * 8)) & 0xff
		blk = binary.LittleEndian.Uint32(buf[idx*4:])
		c.Expect(blk != 0, "uid %d missing from quota tree", uid)
	}
	_, err = f.ReadAt(buf, qoff(blk))
	c.Must(err, "reading quota leaf block")
	for i := 0; i < (1024-16)/72; i++ {
		entry := buf[16+i*72:]
		if binary.LittleEndian.Uint32(entry) == uid {
			binary.LittleEndian.PutUint64(entry[8:], inodeHard)
			binary.LittleEndian.PutUint64(entry[32:], blockHardKiB)
			_, err = f.WriteAt(buf, qoff(blk))
			c.Must(err, "writing quota limits")
			return
		}
	}
	c.Fatalf("uid %d not found in quota leaf", uid)
}

func testMMPCleanUnmount(c *harness.Ctx) {
	part := mkfsExt4(c, "e12_mmp", "", 64, "-O", "mmp")
	disk, _, letter := attachSingleExt4(c, "e12m", part, harness.DiskOpts{}, "E12 MMP")
	defer os.Remove(disk)

	c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%s:\mmp.txt', 'alive')`, letter), time.Minute)
	ejectClean(c, "e12m")
	verifyAllClean(c, disk, "E12 MMP", true)
}

func testBigallocFiles(c *harness.Ctx) {
	part := mkfsExt4(c, "e12_bigalloc", "", 256, "-O", "bigalloc", "-C", "65536")
	disk, diskNum, letter := attachSingleExt4(c, "e12b", part, harness.DiskOpts{NVMe: true}, "E12 bigalloc")
	defer os.Remove(disk)

	out := runE4Test(c, fmt.Sprintf(`files %s:\ holes`, letter), 5*time.Minute)
	c.Expect(strings.Contains(out, "FILES_HOLES_OK"), "E12 bigalloc holes: %s", out)
	out = runE4Test(c, fmt.Sprintf(`files %s:\ truncate`, letter), 5*time.Minute)
	c.Expect(strings.Contains(out, "FILES_TRUNC_OK"), "E12 bigalloc trunc: %s", out)

	dismountAndDetach(c, "e12b", diskNum, letter)
	verifyAllClean(c, disk, "E12 bigalloc", true)
}

func testCasefoldDirs(c *harness.Ctx) {
	src := e4source(c, ext4img.Opts{SmallFiles: 20, Casefold: true}, "cf-small")
	part := mkfsExt4(c, "e12_cf", src, 128, "-O", "casefold")
	runDebugfs(c, part.img, "set_inode_field /cf flags 0x40000000")
	_ = exec.Command("e2fsck", "-fyD", part.img).Run()

	disk, diskNum, letter := attachSingleExt4(c, "e12c", part, harness.DiskOpts{NVMe: true}, "E12 casefold")
	defer os.Remove(disk)

	out := runE4Test(c, fmt.Sprintf(`casefold %s:`, letter), 5*time.Minute)
	c.Expect(strings.Contains(out, "CASEFOLD_OK"), "E12 casefold: %s", out)

	// Churn 300 files in a child dir of win_cf (inherits +F) so e2fsck verifies casefold htree hashes.
	out = runE4Test(c, fmt.Sprintf(`dirs %s:\win_cf\sub 300`, letter), 5*time.Minute)
	c.Expect(strings.Contains(out, "DIRS_OK"), "E12 casefold dirs: %s", out)

	dismountAndDetach(c, "e12c", diskNum, letter)
	verifyAllClean(c, disk, "E12 casefold", true)
}

const encryptVerityPS = `
$ErrorActionPreference = 'Stop'
$names = (Get-ChildItem '{{l}}:\' -Force).Name -join ','
"NAMES=$names"
try { [IO.File]::ReadAllBytes('{{l}}:\ver.txt').Length | Out-Null; 'VER_READ_OK' } catch { 'VER_READ_FAIL' }
try { [IO.File]::AppendAllText('{{l}}:\ver.txt', 'x'); 'VER_WRITE_ALLOWED' } catch { 'VER_WRITE_REFUSED' }
try { [IO.File]::ReadAllBytes('{{l}}:\enc.txt') | Out-Null; 'ENC_READ_ALLOWED' } catch { 'ENC_READ_REFUSED' }
try { [IO.File]::WriteAllText('{{l}}:\enc.txt', 'x'); 'ENC_WRITE_ALLOWED' } catch { 'ENC_WRITE_REFUSED' }
try { Get-ChildItem '{{l}}:\encdir' -ErrorAction Stop | Out-Null; 'ENCDIR_ALLOWED' } catch { 'ENCDIR_REFUSED' }
[IO.File]::WriteAllText('{{l}}:\plain.txt', 'hello')
'PLAIN_OK'
`

func testEncryptAndVerityInodes(c *harness.Ctx) {
	part := mkfsExt4(c, "e12_ev", "", 64, "-O", "encrypt,verity")
	runHostWalkScript(c, part.img, "e12_ev",
		"create ver.txt 644\nwrite ver.txt 0 12 1\ncreate enc.txt 644\nwrite enc.txt 0 12 2\nmkdir encdir 755\ncreate plain.txt 644\ncommit\n")
	// Set EXT4_VERITY_FL (0x00100000) on ver.txt and EXT4_ENCRYPT_FL (0x00000800) on enc.txt/encdir.
	runDebugfs(c, part.img,
		"set_inode_field /ver.txt flags 0x00180000",
		"set_inode_field /enc.txt flags 0x00080800",
		"set_inode_field /encdir flags 0x00080800",
	)

	disk, _, letter := attachSingleExt4(c, "e12e", part, harness.DiskOpts{}, "E12 encrypt+verity")
	defer os.Remove(disk)

	out := c.PS(harness.RenderPS(encryptVerityPS, map[string]string{"l": letter}), 2*time.Minute).Stdout
	for _, token := range []string{
		"enc.txt", "ver.txt", "encdir", "VER_READ_OK", "VER_WRITE_REFUSED",
		"ENC_READ_REFUSED", "ENC_WRITE_REFUSED", "ENCDIR_REFUSED", "PLAIN_OK",
	} {
		c.Expect(strings.Contains(out, token), "E12 encrypt+verity missing %q:\n%s", token, out)
	}
	ejectClean(c, "e12e")

	// e2fsck rejects synthetic encrypted inodes without an fscrypt xattr context, so verify plain.txt via host core.
	imgs := extractExt4Partitions(c, disk)
	c.Expect(len(imgs) == 1, "E12 encrypt+verity: expected 1 partition")
	defer os.Remove(imgs[0])
	host := hostManifest(c, imgs[0], 512)
	c.Expect(host["plain.txt"] != nil && host["plain.txt"].Content == ext4img.CrcOf([]byte("hello")),
		"E12 plain.txt content mismatch")
}

// ---- E13: Large Volume (>16 TiB, 64bit) ----

func testLargeVolume(c *harness.Ctx) {
	const partSize = 18 * image.TiB
	disk := c.Path("e13_18t.disk")
	os.Remove(disk)
	defer os.Remove(disk)

	offs, err := image.GPTDisk(disk, []image.Part{{Size: partSize, GPT: "8300"}}, partSize+8*image.MiB)
	c.Must(err, "creating 18 TiB sparse GPT disk")
	partOff := offs[0]

	outb, err := exec.Command("mkfs.ext4", "-F", "-q", "-L", "e13_18t", "-b", "4096", "-O", "64bit",
		"-i", "67108864", "-E", fmt.Sprintf("offset=%d,lazy_itable_init=0,lazy_journal_init=0", partOff),
		disk, strconv.FormatInt(partSize/4096, 10)).CombinedOutput()
	c.Must(err, "mkfs.ext4 18 TiB: %s", report.Tail(string(outb), 2000))

	diskNum := c.Attach("e13", disk, harness.DiskOpts{NVMe: true})
	letter := waitExt4Volumes(c, diskNum, 1, "E13 18 TiB")[1].Letter()
	out := runE4Test(c, fmt.Sprintf(`large %s:`, letter), 10*time.Minute)
	c.Expect(strings.Contains(out, "LARGE_OK"), "E13 large volume: %s", out)
	c.Logf("E13: %s", strings.TrimSpace(out))
	dismountAndDetach(c, "e13", diskNum, letter)

	sb, err := image.ReadAt(disk, partOff+1024, 1024)
	c.Must(err, "reading 18 TiB superblock")
	blocks := uint64(binary.LittleEndian.Uint32(sb[4:])) | (uint64(binary.LittleEndian.Uint32(sb[0x150:])) << 32)
	c.Expect(blocks > 0x100000000, "E13 block count %d does not exceed 2^32", blocks)
	c.Logf("E13 verified: %d blocks (%.2f TiB)", blocks, float64(blocks*4096)/(1<<40))
}
