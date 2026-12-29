// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:     "L2",
		Name:   "unlock",
		Run:    testUnlock,
		Memory: 6144, // needed for Argon2id with 4 GiB, the maximum for LUKS2
		Title: "unlocking: passphrases, key slots (Argon2id up to 4 GiB, Argon2i, PBKDF2), key files, unicode; unsupported and " +
			"damaged headers, the secondary header, detached headers (and on the wrong device), PARTUUID=",
	})
}

const (
	unlockPayload     = 16 * MiB
	unicodePassphrase = "pässwörd ünïcødé 日本語 🔑"
)

// kdfSlots are key slots with KDFs and costs that are used in practice.
var kdfSlots = []struct {
	slot int
	what string
	args string // for luksAddKey
}{
	{
		slot: 3,
		what: "argon2id 1 GiB x4", // default for cryptsetup
		args: "--pbkdf argon2id --pbkdf-memory 1048576 --pbkdf-parallel 4 --pbkdf-force-iterations 4",
	},
	{
		slot: 4,
		what: "argon2i 256 MiB x1",
		args: "--pbkdf argon2i --pbkdf-memory 262144 --pbkdf-parallel 1 --pbkdf-force-iterations 6",
	},
	{
		slot: 5,
		what: "pbkdf2-sha512 1M",
		args: "--pbkdf pbkdf2 --hash sha512 --pbkdf-force-iterations 1000000",
	},
	{
		slot: 6,
		what: "argon2id 4 GiB x4", // maximum memory allowed by the format
		args: "--pbkdf argon2id --pbkdf-memory 4194304 --pbkdf-parallel 4 --pbkdf-force-iterations 4",
	},
}

func getKDFPassphrase(slot int) string {
	return fmt.Sprintf("kdf slot %d passphrase", slot)
}

func testUnlock(c *harness.Ctx) {
	seed := c.Seed + 2
	disk := createVariants(c, createManyKeys(c, seed))

	checkKeySlots(c, disk.getPartition("good"))
	checkBadHeaders(c, disk)
	checkGoodHeaders(c, disk, seed)
	checkDetachedOnNTFS(c)
	checkDetachedOnBtrfs(c)
	checkPartUUID(c, disk.number, seed)
	checkUsage(c)
}

// createManyKeys creates a container with a passphrase, part of a key file, a Unicode passphrase,
// and kdfSlots. It copies the key file and a backup of the header (l2_header.img) to the guest.
func createManyKeys(c *harness.Ctx, seed uint64) *luks.Container {
	container := c.CreatePatternContainer("l2_base", luks.Default(), unlockPayload, seed)
	keyFile := c.Path("l2_keyfile.bin")

	c.Must(os.WriteFile(keyFile, pattern.Bytes(c.Seed, 77, 4096), 0o644), "writing the key file")

	part := []string{"--new-keyfile-offset", "100", "--new-keyfile-size", "64"}

	c.Must(container.AddKey(keyFile, append(part, luks.FastKDF...)...), "adding the key file slot")
	addPassphrase(c, container, unicodePassphrase, luks.FastKDF...)

	for _, kdf := range kdfSlots {
		args := append([]string{"--new-key-slot", strconv.Itoa(kdf.slot)}, strings.Fields(kdf.args)...)

		addPassphrase(c, container, getKDFPassphrase(kdf.slot), args...)
	}

	header := c.Path("l2_header.img")

	c.Must(container.BackupHeader(header), "backing up the header")
	c.Push(keyFile, header)

	return container
}

func addPassphrase(c *harness.Ctx, container *luks.Container, added string, args ...string) {
	file := c.Path("added_passphrase.txt")

	c.Must(os.WriteFile(file, []byte(added), 0o644), "writing a passphrase")
	c.Must(container.AddKey(file, args...), "adding the passphrase %q", added)
}

// checkKeySlots tries all of the keys, as well as wrong ones.
func checkKeySlots(c *harness.Ctx, device string) {
	for _, try := range []struct {
		why        string
		passphrase string
		args       string
		slot       int // slot that should be used, or -1 if it shouldn't open
	}{
		{why: "wrong passphrase", passphrase: "wrong passphrase", slot: -1},
		{why: "right passphrase", passphrase: passphrase, slot: 0},
		{why: "unicode passphrase (UTF-8, as cryptsetup hashes it)", passphrase: unicodePassphrase, slot: 2},
		{why: "unicode passphrase limited to slot 0", passphrase: unicodePassphrase, args: "--key-slot 0", slot: -1},
		{why: "slot 0's passphrase limited to slot 2", passphrase: passphrase, args: "--key-slot 2", slot: -1},
		{why: "unicode passphrase limited to its own slot", passphrase: unicodePassphrase, args: "--key-slot 2", slot: 2},
		{why: "slot 6's passphrase limited to slot 3", passphrase: getKDFPassphrase(6), args: "--key-slot 3", slot: -1},
	} {
		tryKey(c, device, try.why, &try.passphrase, try.args, try.slot)
	}

	for _, try := range []struct {
		why  string
		args string
		slot int
	}{
		{why: "key file with offset and size", args: "--keyfile-offset 100 --keyfile-size 64", slot: 1},
		{why: "key file at the wrong offset", args: "--keyfile-offset 99 --keyfile-size 64", slot: -1},
		{why: "key file one byte short", args: "--keyfile-offset 100 --keyfile-size 63", slot: -1},
		{why: "whole key file", slot: -1},
	} {
		tryKey(c, device, try.why, nil, "--key-file "+c.Tool("l2_keyfile.bin")+" "+try.args, try.slot)
	}

	for _, kdf := range kdfSlots {
		started := time.Now()

		tryKey(c, device, kdf.what+" slot (all slots searched)", harness.Pass(getKDFPassphrase(kdf.slot)), "", kdf.slot)
		c.Logf("%s: unlocked slot %d in %.1f s", kdf.what, kdf.slot, time.Since(started).Seconds())
	}
}

func tryKey(c *harness.Ctx, device, why string, tried *string, args string, slot int) {
	code, out := c.Winluks("open "+device+" --test-passphrase "+args, vm.WinluksOpts{Passphrase: tried})

	if slot < 0 {
		c.Expect(code == 2, "%s: exit code %d, expected 2:\n%s", why, code, out)

		return
	}

	c.Expect(code == 0, "%s: exit code %d, expected 0:\n%s", why, code, out)
	c.Expect(strings.Contains(out, fmt.Sprintf("key slot %d", slot)), "%s: not slot %d opened it:\n%s", why, slot, out)
}

// checkPartUUID uses the GUID of the GPT partition, which stays the same if disk numbers change.
func checkPartUUID(c *harness.Ctx, disk int, seed uint64) {
	out := c.MustRunPS(fmt.Sprintf("(Get-Partition -DiskNumber %d -PartitionNumber 1).Guid", disk), 2*time.Minute)
	guid := strings.Trim(getLastLine(out), "{}")
	volume := openDevice(c, "PARTUUID="+guid, "")

	checkContent(c, "opened by PARTUUID=", volume.device, seed, unlockPayload)
	volume.close(c)

	code, _ := c.Winluks("open PARTUUID=01234567-89ab-cdef-0123-456789abcdef --no-letter",
		vm.WinluksOpts{Passphrase: harness.Pass(passphrase)})

	c.Expect(code != 0, "open by an unknown PARTUUID: exit code %d", code)
}

func getLastLine(text string) string {
	text = strings.TrimSpace(text)

	return strings.TrimSpace(text[strings.LastIndexByte(text, '\n')+1:])
}

func checkUsage(c *harness.Ctx) {
	code, _ := c.Winluks("open", vm.WinluksOpts{})

	c.Expect(code == 1, "open without a device: exit code %d, expected 1", code)

	code, _ = c.Winluks("open diskX9 --bogus", vm.WinluksOpts{})

	c.Expect(code == 1, "unknown option: exit code %d, expected 1", code)

	code, _ = c.Winluks("open disk999", vm.WinluksOpts{Passphrase: harness.Pass(passphrase)})

	c.Expect(code != 0, "a nonexistent disk opened")
}
