// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{ID: "L2", Name: "unlock", Run: unlock, Memory: 6144, // (for Argon2id at 4 GiB, LUKS2's maximum)
		Title: "unlocking: passphrases, key slots (Argon2id up to 4 GiB, Argon2i, PBKDF2), key files, unicode; unsupported and " +
			"damaged headers, the secondary header, detached headers (and on the wrong device), PARTUUID="})
}

// plainDisk plugs in a disk without encryption: NTFS on one MBR partition at letter (made
// by Windows). Returns the image.
func plainDisk(c *harness.Ctx, id string, size int64, letter string) string {
	img := c.Path(id + ".img")

	c.Must(image.CreateSparse(img, size), "making %s", id)

	n := c.Attach(id, img, harness.DiskOpts{})

	c.MustRunPS(fmt.Sprintf("Get-Disk -Number %d | Initialize-Disk -PartitionStyle MBR -PassThru | "+
		"New-Partition -UseMaximumSize -DriveLetter %s | Format-Volume -FileSystem NTFS -NewFileSystemLabel BASE -Confirm:$false | Out-Null",
		n, letter), 10*time.Minute)

	return img
}

// wrongDevice points a detached header at the wrong device (disk numbers shift when disks come
// and go): one with a file system or a partition table is refused, by the CLI and by the driver
// (CLI check skipped), and nothing on it changes.
//
// Windows writes to a mounted NTFS volume on its own now and then (its log, System Volume
// Information), even after it has settled. So a disk that changed is tried again, with a new
// one each time: a write of ours would show up on every one of them.
func wrongDevice(c *harness.Ctx, pw string) {
	const tries = 3

	for try := 1; ; try++ {
		pl := c.NextLetter()
		id := fmt.Sprintf("l2plain%d", try)
		plain := plainDisk(c, id, 64*MiB, pl)
		np := c.DiskNumber(id)
		var before string

		for i := 0; ; i++ {
			c.MustRunPS("Write-VolumeCache "+pl, time.Minute)

			h1, err := image.HashFile(plain)

			c.Must(err, "hashing the plain disk")
			time.Sleep(3 * time.Second)
			c.MustRunPS("Write-VolumeCache "+pl, time.Minute)

			h2, err := image.HashFile(plain)

			c.Must(err, "hashing the plain disk")

			if h1 == h2 || i == 10 {
				before = h2

				break
			}
		}

		for _, w := range []struct{ dev, what string }{{fmt.Sprintf("disk%dp1", np), "an NTFS partition"}, {fmt.Sprintf("disk%d", np), "a partitioned whole disk"}} {
			args := "open " + w.dev + " --header " + c.Tool("l2_header.img") + " --no-letter"
			rc, out := c.Winluks(args, vm.WinluksOpts{Passphrase: &pw})

			c.Expect(rc == 3 && strings.Contains(out, "not the data of this container"), "detached header on %s: exit code %d:\n%s", w.what, rc, out)

			if strings.HasSuffix(w.dev, "p1") {
				c.Logf("detached header on %s: refused by the CLI", w.what)

				continue // mounted: the driver's exclusive open would fail as busy before its own check
			}

			rc, out = c.Winluks(args, vm.WinluksOpts{Passphrase: &pw, Env: map[string]string{"WINLUKS_TEST_SKIP_DEVICE_CHECK": "1"}})

			c.Expect(rc != 0 && strings.Contains(out, "partition table, a file system or another container"),
				"the driver opened %s with a detached header: exit code %d:\n%s", w.what, rc, out)

			c.Logf("detached header on %s: refused by the CLI and by the driver", w.what)
		}

		c.ExpectNoneOpen("a refused open left a volume behind")
		c.Detach(id)

		after, err := image.HashFile(plain)

		c.Must(err, "hashing the plain disk")

		_ = os.Remove(plain)

		if after == before {
			return
		}

		c.Logf("the plain disk changed (disk %d of %d)", try, tries)
		c.Expect(try < tries, "a refused open changed the disk (%d of %d times)", try, tries)
	}
}

// btrfsDevice does the same with a disk that is Btrfs from end to end, whose superblock is
// 64 KiB in. Only its magic is there, so WinBtrfs doesn't mount it and it isn't busy.
func btrfsDevice(c *harness.Ctx, pw string) {
	img := c.Path("l2btrfs.img")

	c.Must(image.CreateSparse(img, 64*MiB), "making the Btrfs disk")

	f, err := os.OpenFile(img, os.O_WRONLY, 0)

	c.Must(err, "opening the Btrfs disk")

	_, err = f.WriteAt([]byte("_BHRfS_M"), 64*1024+64)

	c.Must(errors.Join(err, f.Close()), "writing Btrfs' magic")

	before, err := image.HashFile(img)

	c.Must(err, "hashing the Btrfs disk")

	args := fmt.Sprintf("open disk%d --header %s --no-letter", c.Attach("l2btrfs", img, harness.DiskOpts{}), c.Tool("l2_header.img"))
	rc, out := c.Winluks(args, vm.WinluksOpts{Passphrase: &pw})

	c.Expect(rc == 3 && strings.Contains(out, "a Btrfs file system"), "detached header on a Btrfs disk: exit code %d:\n%s", rc, out)

	rc, out = c.Winluks(args, vm.WinluksOpts{Passphrase: &pw, Env: map[string]string{"WINLUKS_TEST_SKIP_DEVICE_CHECK": "1"}})

	c.Expect(rc != 0 && strings.Contains(out, "partition table, a file system or another container"),
		"the driver opened a Btrfs disk with a detached header: exit code %d:\n%s", rc, out)

	c.ExpectNoneOpen("a refused open left a volume behind")
	c.Detach("l2btrfs")

	after, err := image.HashFile(img)

	c.Must(err, "hashing the Btrfs disk")
	c.Expect(after == before, "a refused open changed the Btrfs disk")
}

const (
	unlockPayload = 16 * MiB
	unicodePass   = "pässwörd ünïcødé 日本語 🔑"
)

func unlock(c *harness.Ctx) {
	seed := c.Seed + 2
	nd, part := headerVariants(c, manyKeys(c, seed))

	keySlots(c, part["good"])
	badHeaders(c, part)
	waysIn(c, part, seed)
	wrongDevice(c, pw)
	btrfsDevice(c, pw)
	openByPartUUID(c, nd, seed)
	usage(c)
}

// kdfSlots are key slots with the KDFs and costs people use: slot 3 cryptsetup's default Argon2id
// (1 GiB, 4 threads), slot 4 Argon2i, slot 5 PBKDF2-SHA512 with a million iterations,
// slot 6 Argon2id at the format's maximum memory (4 GiB).
var kdfSlots = []struct {
	slot int
	what string
	args []string
}{
	{3, "argon2id 1 GiB x4", []string{"--pbkdf", "argon2id", "--pbkdf-memory", "1048576", "--pbkdf-parallel", "4", "--pbkdf-force-iterations", "4"}},
	{4, "argon2i 256 MiB x1", []string{"--pbkdf", "argon2i", "--pbkdf-memory", "262144", "--pbkdf-parallel", "1", "--pbkdf-force-iterations", "6"}},
	{5, "pbkdf2-sha512 1M", []string{"--pbkdf", "pbkdf2", "--hash", "sha512", "--pbkdf-force-iterations", "1000000"}},
	{6, "argon2id 4 GiB x4", []string{"--pbkdf", "argon2id", "--pbkdf-memory", "4194304", "--pbkdf-parallel", "4", "--pbkdf-force-iterations", "4"}},
}

// manyKeys makes a container with a passphrase, a part of a key file, a unicode passphrase and the kdfSlots; the key
// file and a backup of its header (l2_header.img) are put into the guest.
func manyKeys(c *harness.Ctx, seed uint64) *luks.Container {
	base := c.CreatePatternContainer("l2_base", luks.Default(), unlockPayload, seed)
	kf := c.Path("l2_keyfile.bin")

	c.Must(os.WriteFile(kf, pattern.Bytes(c.Seed, 77, 4096), 0o644), "writing the key file")

	slot2 := c.Path("l2_slot2.txt")

	c.Must(os.WriteFile(slot2, []byte(unicodePass), 0o644), "writing a passphrase")
	c.Must(base.AddKey(kf, append([]string{"--new-keyfile-offset", "100", "--new-keyfile-size", "64"}, luks.FastKDF...)...), "adding the key file slot")
	c.Must(base.AddKey(slot2, luks.FastKDF...), "adding the unicode slot")

	for _, k := range kdfSlots {
		f := c.Path(fmt.Sprintf("l2_kdf%d.txt", k.slot))

		c.Must(os.WriteFile(f, []byte(fmt.Sprintf("kdf slot %d passphrase", k.slot)), 0o644), "writing a passphrase")
		c.Must(base.AddKey(f, append([]string{"--new-key-slot", strconv.Itoa(k.slot)}, k.args...)...), "adding key slot %d", k.slot)
	}

	hdrBackup := c.Path("l2_header.img")

	c.Must(base.BackupHeader(hdrBackup), "backing up the header")
	c.Push(kf, hdrBackup)

	return base
}

// headerVariants puts a copy of the container into a GPT partition for each way its header can be, and returns the
// disk's number and the partitions' names.
func headerVariants(c *harness.Ctx, base *luks.Container) (nd int, part map[string]string) {
	hdrSize, err := luks.ReadHeaderSize(base.Path)

	c.Must(err, "reading the header size")

	type variant struct {
		name string
		edit func(p string) error
	}

	variants := []variant{
		{"good", func(string) error { return nil }},
		{"reencrypt", func(p string) error {
			return luks.Cryptsetup([]byte(pw), append(append([]string{"reencrypt", "--init-only", "--key-slot", "0"}, luks.FastKDF...), "--key-file", "-", p)...)
		}},
		{"serpent", func(p string) error {
			return luks.RewriteJSON(p, func(md map[string]any) { luks.GetObject(md, "segments", "0")["encryption"] = "serpent-xts-plain64" })
		}},
		{"integrity", func(p string) error {
			return luks.RewriteJSON(p, func(md map[string]any) {
				luks.GetObject(md, "segments", "0")["integrity"] = map[string]any{"type": "hmac(sha256)", "journal_encryption": "none", "journal_integrity": "none"}
			})
		}},
		{"future", func(p string) error {
			return luks.RewriteJSON(p, func(md map[string]any) {
				luks.GetObject(md, "config")["requirements"] = map[string]any{"mandatory": []any{"future-feature"}}
			})
		}},
		{"badprimary", func(p string) error { return luks.Corrupt(p, 0, 8) }},
		{"badboth", func(p string) error {
			if err := luks.Corrupt(p, 0, 8); err != nil {
				return err
			}

			return luks.Corrupt(p, hdrSize, 8)
		}},
		{"wiped", func(p string) error { return luks.Wipe(p, 0, luks.DataOffset) }},
		// mkfs.exfat leaves the second header where it was
		{"reformatted", func(p string) error { return image.WriteAt(p, 0, []byte("\xeb\x76\x90EXFAT   ")) }},
	}

	var parts []image.Part

	for _, v := range variants {
		p := c.Path("l2_" + v.name + ".luks")

		c.Must(image.CopyRegion(base.Path, 0, p, 0, base.TotalSize(), true), "copying the container")
		c.Must(v.edit(p), "making the %s variant", v.name)

		parts = append(parts, image.Part{Source: p, Size: base.TotalSize(), GPT: "8300"})
	}

	disk := c.Path("l2_gpt.img")
	offs, err := image.CreateGPTDisk(disk, parts, base.TotalSize()*int64(len(parts))+4*MiB)

	c.Must(err, "making the GPT disk")

	for i, v := range variants {
		c.Protect("l2 "+v.name, disk, offs[i], luks.DataOffset)

		_ = os.Remove(parts[i].Source)
	}

	nd = c.Attach("l2", disk, harness.DiskOpts{})
	part = map[string]string{}

	for i, v := range variants {
		part[v.name] = fmt.Sprintf("disk%dp%d", nd, i+1)
	}

	return nd, part
}

// keySlots tries every key, and wrong ones.
func keySlots(c *harness.Ctx, good string) {
	tp := func(dev string, pass *string, args string, want int, why string) string {
		rc, out := c.Winluks("open "+dev+" --test-passphrase "+args, vm.WinluksOpts{Passphrase: pass})

		c.Expect(rc == want, "%s: exit code %d, expected %d:\n%s", why, rc, want, out)

		return out
	}

	p := harness.Pass

	tp(good, p("wrong passphrase"), "", 2, "wrong passphrase")
	tp(good, p(pw), "", 0, "right passphrase")
	tp(good, p(unicodePass), "", 0, "unicode passphrase (UTF-8, as cryptsetup hashes it)")
	tp(good, p(unicodePass), "--key-slot 0", 2, "unicode passphrase limited to slot 0")
	tp(good, p(pw), "--key-slot 2", 2, "slot 0's passphrase limited to slot 2")

	out := tp(good, p(unicodePass), "--key-slot 2", 0, "unicode passphrase limited to its own slot")

	c.Expect(strings.Contains(out, "key slot 2"), "wrong slot reported: %s", out)

	kfg := c.Tool("l2_keyfile.bin")
	out = tp(good, nil, "--key-file "+kfg+" --keyfile-offset 100 --keyfile-size 64", 0, "key file with offset and size")

	c.Expect(strings.Contains(out, "key slot 1"), "the key file opened the wrong slot: %s", out)
	tp(good, nil, "--key-file "+kfg+" --keyfile-offset 99 --keyfile-size 64", 2, "key file at the wrong offset")
	tp(good, nil, "--key-file "+kfg+" --keyfile-offset 100 --keyfile-size 63", 2, "key file one byte short")
	tp(good, nil, "--key-file "+kfg, 2, "whole key file")

	for _, k := range kdfSlots {
		t0 := time.Now()
		out := tp(good, p(fmt.Sprintf("kdf slot %d passphrase", k.slot)), "", 0, k.what+" slot (all slots searched)")

		c.Expect(strings.Contains(out, fmt.Sprintf("key slot %d", k.slot)), "%s: wrong slot reported: %s", k.what, out)
		c.Logf("%s: unlocked slot %d in %.1f s", k.what, k.slot, time.Since(t0).Seconds())
	}

	tp(good, p("kdf slot 6 passphrase"), "--key-slot 3", 2, "slot 6's passphrase limited to slot 3")
}

// badHeaders: what can't be opened is refused with exit code 3; the reason goes into the log.
func badHeaders(c *harness.Ctx, part map[string]string) {
	for _, r := range []struct{ name, why string }{{"reencrypt", "reencryption in progress"}, {"serpent", "serpent cipher"},
		{"integrity", "dm-integrity"}, {"future", "unknown mandatory requirement"}, {"badboth", "both headers damaged"}, {"wiped", "no header"},
		{"reformatted", "another file system now, only the second header left"}} {
		out := c.OpenExpecting(part[r.name], pw, "--no-letter", 3)
		lines := strings.Split(strings.TrimSpace(out), "\n")

		c.Logf("%s: refused: %s", r.why, strings.TrimSpace(lines[len(lines)-1]))
	}
}

// waysIn reads the right data through each way in: the good header, the secondary header alone (the
// driver must look for it at the secondary offset), a detached header (the device's own
// header area is zeroes).
func waysIn(c *harness.Ctx, part map[string]string, seed uint64) {
	for _, w := range []struct{ dev, args, what string }{
		{part["good"], "", "the header"},
		{part["badprimary"], "", "the secondary header"},
		{part["wiped"], "--header " + c.Tool("l2_header.img"), "a detached header"},
	} {
		o := c.Open(w.dev, pw, "--no-letter "+w.args)

		checkPattern(c, "opened through "+w.what, o.Volume, seed, unlockPayload)

		if strings.Contains(w.what, "detached") {
			c.Expect(strings.Contains(c.ReadStatus(), "detached-header"), "status doesn't show the detached header")
		}

		c.Close(strconv.Itoa(o.Volume))
	}
}

// openByPartUUID uses the GPT partition's own GUID, stable when disk numbers change.
func openByPartUUID(c *harness.Ctx, nd int, seed uint64) {
	out := c.MustRunPS(fmt.Sprintf("(Get-Partition -DiskNumber %d -PartitionNumber 1).Guid", nd), 2*time.Minute)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	guid := strings.Trim(strings.TrimSpace(lines[len(lines)-1]), "{}")
	o := c.Open("PARTUUID="+guid, pw, "--no-letter")

	checkPattern(c, "opened by PARTUUID=", o.Volume, seed, unlockPayload)
	c.Close(strconv.Itoa(o.Volume))

	rc, _ := c.Winluks("open PARTUUID=01234567-89ab-cdef-0123-456789abcdef --no-letter", vm.WinluksOpts{Passphrase: harness.Pass(pw)})

	c.Expect(rc != 0, "open by an unknown PARTUUID: exit code %d", rc)
}

func usage(c *harness.Ctx) {
	rc, _ := c.Winluks("open", vm.WinluksOpts{})

	c.Expect(rc == 1, "open without a device: exit code %d, expected 1", rc)

	rc, _ = c.Winluks("open diskX9 --bogus", vm.WinluksOpts{})

	c.Expect(rc == 1, "unknown option: exit code %d, expected 1", rc)

	rc, _ = c.Winluks("open disk999", vm.WinluksOpts{Passphrase: harness.Pass(pw)})

	c.Expect(rc != 0, "a nonexistent disk opened")
}
