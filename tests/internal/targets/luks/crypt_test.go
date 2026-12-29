// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
)

// TestCrypterAgreesWithCryptsetup checks that our own encryption, which we use to check what the
// driver has written on volumes that are too large to be decrypted completely, has the same results
// as cryptsetup for all formats used by the tests.
func TestCrypterAgreesWithCryptsetup(t *testing.T) {
	requireCryptsetup(t)

	formats := []Format{
		LUKS2("aes-xts-plain64", 512, 4096),
		LUKS2("aes-xts-plain64", 256, 512),
		LUKS2("aes-cbc-essiv:sha256", 256, 4096),
		LUKS2("aes-cbc-essiv:sha256", 192, 4096),
		LUKS2("aes-xts-plain", 512, 4096),
		LUKS2("aes-cbc-plain64", 128, 2048),
		LUKS1("aes-xts-plain64", 512, "sha512"),
		LUKS1("aes-cbc-essiv:sha256", 256, "sha256"),
		LUKS1("aes-cbc-plain", 256, "sha1"),
	}

	for i, format := range formats {
		t.Run(format.String(), func(t *testing.T) { compareWithCryptsetup(t, format, uint64(100+i)) })
	}
}

func compareWithCryptsetup(t *testing.T, format Format, seed uint64) {
	const size = 4 << 20

	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.img")

	check(t, pattern.WriteImage(plain, size, seed))

	c, err := Create("t", filepath.Join(dir, "c.luks"), []byte("pw"), format, size, plain)

	check(t, err)

	regions := []region{
		{off: 0, length: 64 << 10},
		{off: 1024, length: 1024}, // within an encryption sector, like the ext4 superblock
		{off: 1 << 20, length: 8 << 10},
		{off: size - 16<<10, length: 16 << 10},
	}

	for _, r := range regions {
		got, err := c.DecryptRegion(r.off, r.length, "", 0)

		check(t, err)

		if !bytes.Equal(got, r.pattern(seed, 0)) {
			t.Errorf("decrypting %d+%d gives the wrong bytes", r.off, r.length)
		}
	}

	// Now the other way round, with cryptsetup decrypting what we have encrypted.
	changed := region{off: 1 << 20, length: 16 << 10}

	check(t, c.EncryptRegion(changed.off, changed.pattern(seed, 5)))

	byCryptsetup := filepath.Join(dir, "cryptsetup.img")

	check(t, c.DecryptWithCryptsetup(byCryptsetup, "", 0))

	if !bytes.Equal(changed.read(t, byCryptsetup), changed.pattern(seed, 5)) {
		t.Errorf("cryptsetup doesn't decrypt what the host encrypted")
	}

	for _, r := range []region{regions[0], regions[3]} {
		if !bytes.Equal(r.read(t, byCryptsetup), r.pattern(seed, 0)) {
			t.Errorf("cryptsetup decrypts the payload Create encrypted wrongly at %d+%d", r.off, r.length)
		}
	}

	byHost := filepath.Join(dir, "host.img")

	check(t, c.DecryptTo(byHost, "", 0))

	if hash(t, byHost) != hash(t, byCryptsetup) {
		t.Errorf("DecryptTo disagrees with cryptsetup")
	}
}

// TestSparsePayload checks that a sparse plaintext stays sparse in the container, i.e. that only
// the parts containing data get encrypted.
func TestSparsePayload(t *testing.T) {
	requireCryptsetup(t)

	const size = 1 << 30

	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.img")
	parts := []region{
		{off: 4096, length: 8 << 10},
		{off: 500 << 20, length: 128 << 10}, // zeroes, which count as data unlike a hole
		{off: size - 8192, length: 8192},
	}

	check(t, image.CreateSparse(plain, size))
	check(t, image.WriteAt(plain, parts[0].off, parts[0].pattern(7, 0)))
	check(t, image.WriteAt(plain, parts[1].off, make([]byte, parts[1].length)))
	check(t, image.WriteAt(plain, parts[2].off, parts[2].pattern(7, 0)))

	c, err := Create("t", filepath.Join(dir, "c.luks"), []byte("pw"), LUKS2("aes-xts-plain64", 512, 4096), size, plain)

	check(t, err)

	var stat syscall.Stat_t

	check(t, syscall.Stat(c.Path, &stat))

	if mib := stat.Blocks * 512 >> 20; mib > 32 {
		t.Errorf("the container takes %d MiB for a few KiB of data", mib)
	}

	for _, r := range parts {
		got, err := c.DecryptRegion(r.off, r.length, "", 0)

		check(t, err)

		if !bytes.Equal(got, r.read(t, plain)) {
			t.Errorf("%d+%d doesn't decrypt to the plaintext", r.off, r.length)
		}

		if image.IsZero(region{off: c.DataOffset + r.off, length: r.length}.read(t, c.Path)) {
			t.Errorf("%d+%d wasn't encrypted", r.off, r.length)
		}
	}

	decrypted := filepath.Join(dir, "dec.img")

	check(t, c.DecryptTo(decrypted, "", 0))

	if hash(t, plain) != hash(t, decrypted) {
		t.Errorf("DecryptTo doesn't give the sparse plaintext back")
	}

	checkMoveTo(t, c, plain)
}

// checkMoveTo checks that MoveTo returns the same plaintext, keeps the header, and frees everything
// else.
func checkMoveTo(t *testing.T, c *Container, plain string) {
	moved := c.Path + ".moved"
	header, err := image.HashRegion(c.Path, 0, c.DataOffset)

	check(t, err)
	check(t, c.MoveTo(moved))

	if hash(t, plain) != hash(t, moved) {
		t.Errorf("MoveTo doesn't give the sparse plaintext back")
	}

	after, err := image.HashRegion(c.Path, 0, c.DataOffset)

	check(t, err)

	if after != header {
		t.Errorf("MoveTo changed the header")
	}

	check(t, image.VisitData(c.Path, c.DataOffset, c.PayloadSize, func(off, n int64) error {
		t.Errorf("MoveTo left %d bytes at %d", n, off)

		return nil
	}))
}

// region is a part of a payload.
type region struct {
	off    int64
	length int64
}

func (r region) pattern(seed, generation uint64) []byte {
	first, end := r.off/pattern.UnitSize, (r.off+r.length)/pattern.UnitSize

	return pattern.Uniform(seed, uint64(first), int(end-first), generation)
}

func (r region) read(t *testing.T, path string) []byte {
	data, err := image.ReadAt(path, r.off, r.length)

	check(t, err)

	return data
}

func requireCryptsetup(t *testing.T) {
	if _, err := exec.LookPath("cryptsetup"); err != nil {
		t.Skip("no cryptsetup")
	}
}

func check(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func hash(t *testing.T, path string) string {
	sum, err := image.HashFile(path)

	check(t, err)

	return sum
}
