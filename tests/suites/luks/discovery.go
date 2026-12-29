// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs/ntfs"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:   "L1",
		Name: "discovery",
		Run:  testDiscovery,
		Title: "discovery: list and dump on GPT, MBR and whole disks; open and close by every name form (UUID=, diskNpM, " +
			"\\\\.\\PhysicalDriveN, letter, volume number)",
	})
}

// place is a container on one of the test's disks.
type place struct {
	device     string // diskNpM
	version    string // LUKS version, as shown by winluks
	container  *luks.Container
	seed       uint64
	passphrase string
	openAs     string // name to use for opening it
}

// discoveryDisks are three disks. The first has a GPT with a container, an NTFS partition and
// another container, the second has an MBR with a container, and the third is a container itself.
type discoveryDisks struct {
	first place  // GPT, partition 1
	plain string // GPT, partition 2
	third place  // GPT, partition 3
	mbr   place
	whole place
}

func (d *discoveryDisks) list() []place {
	return []place{d.first, d.third, d.mbr, d.whole}
}

func testDiscovery(c *harness.Ctx) {
	disks := createDiscoveryDisks(c)

	disks.checkList(c)
	disks.checkDump(c)
	disks.checkOpen(c)
}

func createDiscoveryDisks(c *harness.Ctx) *discoveryDisks {
	labelled := luks.Default().WithKDF(luks.Argon2idSmall).WithExtra("--label", "WLDISC2")
	d := &discoveryDisks{
		first: createPlace(c, "l1_l2argon", labelled, 64*MiB, 1),
		third: createPlace(c, "l1_l1essiv", luks.LUKS1("aes-cbc-essiv:sha256", 256, "sha1"), 32*MiB, 2),
		mbr:   createPlace(c, "l1_l2two", luks.LUKS2("aes-xts-plain64", 256, 512), 32*MiB, 3),
		whole: createPlace(c, "l1_l1whole", luks.LUKS1("aes-xts-plain64", 512, "sha512"), 32*MiB, 4),
	}

	d.mbr.passphrase = "second slot"

	addPassphrase(c, d.mbr.container, d.mbr.passphrase, luks.FastKDF...)
	c.ProtectHeader(d.whole.container)

	gpt := d.attachGPT(c)
	d.first.device = fmt.Sprintf("disk%dp1", gpt)
	d.plain = fmt.Sprintf("disk%dp2", gpt)
	d.third.device = fmt.Sprintf("disk%dp3", gpt)
	d.mbr.device = fmt.Sprintf("disk%dp1", d.attachMBR(c))

	whole := c.Attach("l1c", d.whole.container.Path, harness.DiskOpts{})
	d.whole.device = fmt.Sprintf("disk%d", whole)

	d.first.openAs = "UUID=" + d.first.container.UUID
	d.third.openAs = d.third.device
	d.mbr.openAs = d.mbr.device
	d.whole.openAs = fmt.Sprintf(`\\.\PhysicalDrive%d`, whole)

	return d
}

func createPlace(c *harness.Ctx, name string, format luks.Format, size int64, number uint64) place {
	seed := c.Seed*10 + number

	return place{
		version:    fmt.Sprintf("LUKS%d", format.Version),
		container:  c.CreatePatternContainer(name, format, size, seed),
		seed:       seed,
		passphrase: passphrase,
	}
}

func (d *discoveryDisks) attachGPT(c *harness.Ctx) int {
	const plainSize = 32 * MiB

	plain := c.Path("l1_plainntfs.img") // partition that isn't LUKS

	c.Must(ntfs.NTFS{}.Mkfs(plain, plainSize, "PLAINNTFS", 512, nil), "making a plain partition")

	first, third := d.first.container, d.third.container
	disk := c.Path("l1_gpt.img")
	offsets, err := image.CreateGPTDisk(disk, []image.Part{
		{Source: first.Path, Size: first.TotalSize(), GPT: "8300"},
		{Source: plain, Size: plainSize, GPT: "0700"},
		{Source: third.Path, Size: third.TotalSize(), GPT: "0700"},
	}, first.TotalSize()+plainSize+third.TotalSize()+4*MiB)

	c.Must(err, "making the GPT disk")
	c.Protect("GPT partition 1", disk, offsets[0], luks.DataOffset)
	c.Protect("GPT partition 3", disk, offsets[2], luks.DataOffset)

	return c.Attach("l1a", disk, harness.DiskOpts{})
}

func (d *discoveryDisks) attachMBR(c *harness.Ctx) int {
	container := d.mbr.container
	disk := c.Path("l1_mbr.img")
	parts := []image.Part{{Source: container.Path, Size: container.TotalSize(), MBR: 0x83}}
	offsets, err := image.CreateMBRDisk(disk, parts, container.TotalSize()+2*MiB, 512)

	c.Must(err, "making the MBR disk")
	c.Protect("MBR partition 1", disk, offsets[0], luks.DataOffset)

	return c.Attach("l1b", disk, harness.DiskOpts{})
}

// listRow is a line printed by winluks list.
type listRow struct {
	version string
	uuid    string
	rest    string
}

var listRowRE = regexp.MustCompile(`^(disk\d+(?:p\d+)?)\s+[\d.]+ \S+\s+(\S+)(?:\s+(\S+))?(?:\s+(.*))?$`)

func (d *discoveryDisks) checkList(c *harness.Ctx) {
	code, out := c.Winluks("list", vm.WinluksOpts{})

	c.Expect(code == 0, "list failed: %s", out)

	rows := map[string]listRow{}

	for _, line := range strings.Split(out, "\n") {
		if found := listRowRE.FindStringSubmatch(strings.TrimSpace(line)); found != nil {
			rows[found[1]] = listRow{version: found[2], uuid: found[3], rest: found[4]}
		}
	}

	c.Logf("list: %v", rows)

	for _, p := range d.list() {
		row, ok := rows[p.device]

		c.Expect(ok, "list doesn't show %s:\n%s", p.device, out)
		c.Expect(row.version == p.version && row.uuid == p.container.UUID, "list: %s is %v, expected %s %s",
			p.device, row, p.version, p.container.UUID)
	}

	c.Expect(rows[d.plain].version == "-", "list: the plain NTFS partition isn't shown as non-LUKS: %v", rows[d.plain])
	c.Expect(strings.Contains(rows[d.first.device].rest, `label "WLDISC2"`), "list doesn't show the LUKS2 label: %v", rows[d.first.device])
}

var (
	cryptsetupCipher = regexp.MustCompile(`(?:Cipher name|cipher):\s+(\S+)`)
	cryptsetupMode   = regexp.MustCompile(`Cipher mode:\s+(\S+)`)
	luks1Slot        = regexp.MustCompile(`Key Slot \d+: ENABLED`)
	luks2Slot        = regexp.MustCompile(`(?m)^\s+\d+: luks2`)
	winluksSlot      = regexp.MustCompile(`(?m)^\s+\d+: usable`)
)

// checkDump compares the output of winluks dump with that of cryptsetup.
func (d *discoveryDisks) checkDump(c *harness.Ctx) {
	for _, p := range d.list() {
		code, out := c.Winluks("dump "+p.device, vm.WinluksOpts{})

		c.Expect(code == 0, "dump %s failed: %s", p.device, out)

		expected, err := p.container.Dump()

		c.Must(err, "luksDump")
		c.Expect(strings.Contains(out, "UUID:           "+p.container.UUID), "dump %s: wrong UUID:\n%s", p.device, out)

		cipher := cryptsetupCipher.FindStringSubmatch(expected)[1]
		slotRE := luks2Slot

		if p.container.IsLUKS1() {
			cipher += "-" + cryptsetupMode.FindStringSubmatch(expected)[1]
			slotRE = luks1Slot
		}

		c.Expect(strings.Contains(out, "cipher:         "+cipher), "dump %s: cipher isn't %s:\n%s", p.device, cipher, out)

		slots := len(slotRE.FindAllString(expected, -1))

		c.Expect(len(winluksSlot.FindAllString(out, -1)) == slots, "dump %s: %d key slots expected:\n%s\n%s", p.device, slots, out, expected)
	}

	_, out := c.Winluks("dump "+d.first.device, vm.WinluksOpts{})

	for _, detail := range []string{"argon2id", "label:          WLDISC2", "sector size:    4096"} {
		c.Expect(strings.Contains(out, detail), "dump: no %q:\n%s", detail, out)
	}
}

// checkOpen opens containers using each type of name, checks the data, and closes them using each
// type of name.
func (d *discoveryDisks) checkOpen(c *harness.Ctx) {
	var letters []string
	var numbers []int

	for _, p := range d.list() {
		letter := c.NextLetter()
		opened := c.Open(p.openAs, p.passphrase, "--letter "+letter)

		c.Expect(opened.Letter == letter, "open %s: drive letter %q, asked for %s: %s", p.openAs, opened.Letter, letter, opened.Output)
		checkContent(c, p.openAs, guesttools.GetVolumeDevice(opened.Volume), p.seed, p.container.PayloadSize)

		letters = append(letters, letter)
		numbers = append(numbers, opened.Volume)
	}

	status := c.ReadStatus()

	c.Expect(strings.Count(status, "active") == 4, "status doesn't show 4 open volumes:\n%s", status)
	c.OpenExpecting(d.plain, passphrase, "", 3)                   // this isn't LUKS
	c.OpenExpecting(d.first.device, passphrase, "--no-letter", 4) // this is already open, which is exclusive

	c.Close(letters[0] + ":")
	c.Close("UUID=" + d.third.container.UUID)
	c.Close(d.mbr.device)
	c.Close(strconv.Itoa(numbers[3]))
	c.ExpectNoneOpen("volumes left open")

	for _, letter := range letters {
		found := c.RunPS("Test-Path "+letter+":\\", 0).Stdout

		c.Expect(strings.Contains(found, "False"), "drive %s: still exists after close", letter)
	}
}
