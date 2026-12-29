// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:    "E12",
		Name:  "ext4-sidetables",
		Run:   testSideTables,
		Title: "features with side tables: quota/project accounting and hard limits, MMP, bigalloc, casefold (+F lookups, htree, FileCaseSensitiveInformation), encrypted and verity inodes",
	})
}

func testSideTables(c *harness.Ctx) {
	checkQuota(c)
	checkMMP(c)
	checkBigalloc(c)
	checkCasefold(c)
	checkEncryptAndVerity(c)
}

// quotaScript writes to limited.bin, whose owner has a limit of 1 MiB, and to a new file, which has
// a different owner.
const quotaScript = `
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
[IO.File]::WriteAllBytes('{{l}}:\other.bin', (New-Object byte[] 2097152))
'OTHER_OK'
`

func checkQuota(c *harness.Ctx) {
	const user = 4321 // different from the owner of files created by Windows

	part := makePartition(c, "e12_quota", "", 128, "-O", "quota,project")

	repair(c, part.image, "-fy")
	changeWithWalker(c, part.image, "e12_q",
		"create limited.bin 644",
		fmt.Sprintf("chown limited.bin %d %d", user, user),
		"commit",
	)

	limitQuota(c, part.image, user, 1024, 100) // in KiB, and number of inodes

	d := attachDisk(c, "e12q", "E12 quota", part, harness.DiskOpts{NVMe: true})
	out := d.runPS(quotaScript, 2*time.Minute)

	c.Expect(strings.Contains(out, "HALF_OK") && strings.Contains(out, "OVER_REFUSED") && strings.Contains(out, "OTHER_OK"),
		"E12 quota limits:\n%s", out)

	d.dismount()
	d.finishClean()
}

func checkMMP(c *harness.Ctx) {
	d := attachDisk(c, "e12m", "E12 MMP", makePartition(c, "e12_mmp", "", 64, "-O", "mmp"), harness.DiskOpts{})

	d.mustRunPS(`[IO.File]::WriteAllText('{{l}}:\mmp.txt', 'alive')`, time.Minute)
	d.eject()
	d.finishClean()
}

func checkBigalloc(c *harness.Ctx) {
	part := makePartition(c, "e12_bigalloc", "", 256, "-O", "bigalloc", "-C", "65536")
	d := attachDisk(c, "e12b", "E12 bigalloc", part, harness.DiskOpts{NVMe: true})

	d.runTool("FILES_HOLES_OK", `files {{l}}:\ holes`, 5*time.Minute)
	d.runTool("FILES_TRUNC_OK", `files {{l}}:\ truncate`, 5*time.Minute)
	d.dismount()
	d.finishClean()
}

func checkCasefold(c *harness.Ctx) {
	source := prepareSource(c, ext4img.Opts{SmallFiles: 20, Casefold: true}, "cf-small")
	part := makePartition(c, "e12_cf", source, 128, "-O", "casefold")

	changeWithDebugfs(c, part.image, "set_inode_field /cf flags 0x40000000")
	repair(c, part.image, "-fyD")

	d := attachDisk(c, "e12c", "E12 casefold", part, harness.DiskOpts{NVMe: true})

	d.runTool("CASEFOLD_OK", "casefold {{l}}:", 5*time.Minute)

	// Create and delete 300 files in a subdirectory of win_cf, which inherits +F, so that e2fsck
	// checks the hashes in a casefolded htree.
	d.runTool("DIRS_OK", `dirs {{l}}:\win_cf\sub 300`, 5*time.Minute)
	d.dismount()
	d.finishClean()
}

const encryptVerityScript = `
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

func checkEncryptAndVerity(c *harness.Ctx) {
	part := makePartition(c, "e12_ev", "", 64, "-O", "encrypt,verity")

	changeWithWalker(c, part.image, "e12_ev",
		"create ver.txt 644",
		"write ver.txt 0 12 1",
		"create enc.txt 644",
		"write enc.txt 0 12 2",
		"mkdir encdir 755",
		"create plain.txt 644",
		"commit",
	)

	// Set EXT4_VERITY_FL (0x00100000) for ver.txt and EXT4_ENCRYPT_FL (0x00000800) for enc.txt and
	// encdir.
	changeWithDebugfs(c, part.image,
		"set_inode_field /ver.txt flags 0x00180000",
		"set_inode_field /enc.txt flags 0x00080800",
		"set_inode_field /encdir flags 0x00080800",
	)

	d := attachDisk(c, "e12e", "E12 encrypt+verity", part, harness.DiskOpts{})
	out := d.runPS(encryptVerityScript, 2*time.Minute)

	for _, token := range []string{
		"enc.txt", "ver.txt", "encdir", "VER_READ_OK", "VER_WRITE_REFUSED",
		"ENC_READ_REFUSED", "ENC_WRITE_REFUSED", "ENCDIR_REFUSED", "PLAIN_OK",
	} {
		c.Expect(strings.Contains(out, token), "E12 encrypt+verity missing %q:\n%s", token, out)
	}

	d.eject()

	// e2fsck doesn't accept our fake encrypted inodes, as they have no xattr with an fscrypt context.
	// So check plain.txt using the driver's core on the host.
	img := d.extract()
	plain := readHostTree(c, img, 512)["plain.txt"]

	c.Expect(plain != nil && plain.Content == ext4img.ComputeCRC([]byte("hello")), "E12 plain.txt content mismatch")
	d.remove(img)
}
