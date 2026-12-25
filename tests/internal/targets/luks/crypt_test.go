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

// The host's own sector crypto (used to check what the driver wrote far out on volumes too
// big to decrypt whole) must agree with cryptsetup on every format the suite uses.
func TestCrypterAgreesWithCryptsetup(t *testing.T) {
	if _, err := exec.LookPath("cryptsetup"); err != nil {
		t.Skip("no cryptsetup")
	}

	formats := []Format{
		LUKS2("aes-xts-plain64", 512, 4096), LUKS2("aes-xts-plain64", 256, 512), LUKS2("aes-cbc-essiv:sha256", 256, 4096),
		LUKS2("aes-cbc-essiv:sha256", 192, 4096), LUKS2("aes-xts-plain", 512, 4096), LUKS2("aes-cbc-plain64", 128, 2048),
		LUKS1("aes-xts-plain64", 512, "sha512"), LUKS1("aes-cbc-essiv:sha256", 256, "sha256"), LUKS1("aes-cbc-plain", 256, "sha1"),
	}

	const size = 4 << 20

	for i, f := range formats {
		t.Run(f.String(), func(t *testing.T) {
			dir := t.TempDir()
			plain := filepath.Join(dir, "plain.img")
			seed := uint64(100 + i)

			if err := pattern.WriteImage(plain, size, seed); err != nil {
				t.Fatal(err)
			}

			c, err := Create("t", filepath.Join(dir, "c.luks"), []byte("pw"), f, size, plain)

			if err != nil {
				t.Fatal(err)
			}

			for _, r := range [][2]int64{{0, 64 << 10}, {1 << 20, 8 << 10}, {size - 16<<10, 16 << 10}} {
				got, err := c.DecryptRegion(r[0], r[1], "", 0)

				if err != nil {
					t.Fatal(err)
				}

				if !bytes.Equal(got, pattern.Uniform(seed, uint64(r[0]/512), int(r[1]/512), 0)) {
					t.Errorf("decrypting %d+%d disagrees with cryptsetup", r[0], r[1])
				}
			}

			// a region inside an encryption sector (an ext4 superblock: 1 KiB at 1 KiB)
			if got, err := c.DecryptRegion(1024, 1024, "", 0); err != nil {
				t.Fatal(err)
			} else if !bytes.Equal(got, pattern.Uniform(seed, 0, 4, 0)[1024:2048]) {
				t.Errorf("decrypting 1024+1024 gives the wrong bytes")
			}

			// and the other way round: what the host encrypts, cryptsetup decrypts
			data := pattern.Uniform(seed, 2048, 32, 5)

			if err := c.EncryptRegion(1<<20, data); err != nil {
				t.Fatal(err)
			}

			out := filepath.Join(dir, "dec.img")

			if err := c.DecryptWithCryptsetup(out, "", 0); err != nil {
				t.Fatal(err)
			}

			got, err := image.ReadAt(out, 1<<20, int64(len(data)))

			if err != nil {
				t.Fatal(err)
			}

			if !bytes.Equal(got, data) {
				t.Errorf("cryptsetup doesn't decrypt what the host encrypted")
			}

			// DecryptTo (the host's cipher, holes left out) agrees with cryptsetup
			out2 := filepath.Join(dir, "dec2.img")

			if err := c.DecryptTo(out2, "", 0); err != nil {
				t.Fatal(err)
			}

			a, err := image.ReadAt(out, 0, size)

			if err != nil {
				t.Fatal(err)
			}

			b, err := image.ReadAt(out2, 0, size)

			if err != nil {
				t.Fatal(err)
			}

			if !bytes.Equal(a, b) {
				t.Errorf("DecryptTo disagrees with cryptsetup")
			}

			// Create encrypted the payload with the host's cipher: cryptsetup reads it back
			for _, r := range [][2]int64{{0, 64 << 10}, {size - 16<<10, 16 << 10}} {
				if !bytes.Equal(a[r[0]:r[0]+r[1]], pattern.Uniform(seed, uint64(r[0]/512), int(r[1]/512), 0)) {
					t.Errorf("cryptsetup decrypts the payload Create encrypted wrongly at %d+%d", r[0], r[1])
				}
			}
		})
	}
}

// A sparse plaintext stays sparse in the container: only what holds data is encrypted.
func TestSparsePayload(t *testing.T) {
	if _, err := exec.LookPath("cryptsetup"); err != nil {
		t.Skip("no cryptsetup")
	}

	const size = 1 << 30
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.img")

	if err := image.Sparse(plain, size); err != nil {
		t.Fatal(err)
	}

	data := pattern.Uniform(7, 0, 16, 0)
	zeros := make([]byte, 128<<10) // written zeros are data, unlike a hole

	for _, w := range []struct {
		off int64
		b   []byte
	}{{4096, data}, {500 << 20, zeros}, {size - 8192, data[:8192]}} {
		if err := image.WriteAt(plain, w.off, w.b); err != nil {
			t.Fatal(err)
		}
	}

	c, err := Create("t", filepath.Join(dir, "c.luks"), []byte("pw"), LUKS2("aes-xts-plain64", 512, 4096), size, plain)

	if err != nil {
		t.Fatal(err)
	}

	var st syscall.Stat_t

	if err := syscall.Stat(c.Path, &st); err != nil {
		t.Fatal(err)
	}

	if mib := st.Blocks * 512 >> 20; mib > 32 {
		t.Errorf("the container takes %d MiB for a few KiB of data", mib)
	}

	for _, r := range [][2]int64{{4096, int64(len(data))}, {500 << 20, int64(len(zeros))}, {size - 8192, 8192}} {
		got, err := c.DecryptRegion(r[0], r[1], "", 0)

		if err != nil {
			t.Fatal(err)
		}

		want, _ := image.ReadAt(plain, r[0], r[1])

		if !bytes.Equal(got, want) {
			t.Errorf("%d+%d doesn't decrypt to the plaintext", r[0], r[1])
		}

		raw, _ := image.ReadAt(c.Path, c.DataOffset+r[0], r[1])

		if image.AllZero(raw) {
			t.Errorf("%d+%d wasn't encrypted", r[0], r[1])
		}
	}

	out := filepath.Join(dir, "dec.img")

	if err := c.DecryptTo(out, "", 0); err != nil {
		t.Fatal(err)
	}

	if a, b := mustHash(t, plain), mustHash(t, out); a != b {
		t.Errorf("DecryptTo doesn't give the sparse plaintext back")
	}

	// MoveTo gives the same, keeps the header and frees the rest
	header := func() string {
		h, err := image.RegionSHA256(c.Path, 0, c.DataOffset)

		if err != nil {
			t.Fatal(err)
		}

		return h
	}

	before, moved := header(), filepath.Join(dir, "moved.img")

	if err := c.MoveTo(moved); err != nil {
		t.Fatal(err)
	}

	if a, b := mustHash(t, plain), mustHash(t, moved); a != b {
		t.Errorf("MoveTo doesn't give the sparse plaintext back")
	}

	if header() != before {
		t.Errorf("MoveTo changed the header")
	}

	if err := image.DataRanges(c.Path, c.DataOffset, size, func(off, n int64) error {
		t.Errorf("MoveTo left %d bytes at %d", n, off)

		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func mustHash(t *testing.T, p string) string {
	h, err := image.FileSHA256(p)

	if err != nil {
		t.Fatal(err)
	}

	return h
}
