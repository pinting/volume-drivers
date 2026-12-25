// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"cmp"
	"fmt"
	"os"
	"strconv"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
)

// cryptChunk is the granule of the sparse payload conversions: what lies in one is converted
// whole if any of it holds data.
const cryptChunk = 64 << 10

// DecryptTo decrypts the payload into plain, a sparse image; disk/base: where the container
// sits ("" and 0: its own image). It decrypts with the volume key it knows (the cipher code
// that crypt_test checks against cryptsetup) and leaves out what was never written (an
// all-zero chunk of ciphertext, which no written data encrypts to), so a mostly empty
// volume costs little tmpfs; ciphers that code lacks go through cryptsetup.
func (c *Container) DecryptTo(plain, disk string, base int64) error {
	return c.decryptTo(plain, disk, base, false)
}

// MoveTo is DecryptTo that frees the container's data as it goes, so that it isn't in memory twice;
// the header stays. (Not for the ciphers that go through cryptsetup: those are copied.)
func (c *Container) MoveTo(plain string) error {
	return c.decryptTo(plain, "", 0, true)
}

// DecryptWithCryptsetup is DecryptTo by cryptsetup (offline reencrypt --decrypt): an image
// copy, a dense decrypted one and the result.
func (c *Container) DecryptWithCryptsetup(plain, disk string, base int64) error {
	copied, header := plain+".container", plain+".hdr"
	_ = os.Remove(copied)
	_ = os.Remove(header)

	defer os.Remove(copied)
	defer os.Remove(header)

	if err := image.CopyRegion(cmp.Or(disk, c.Path), base, copied, 0, c.TotalSize(), true); err != nil {
		return err
	}

	if c.IsLUKS1() { // offline LUKS1 reencryption needs a loop device: convert (metadata only)
		if _, err := hostexec.Must(nil, cryptsetupArgs("convert", "--type", "luks2", copied)...); err != nil {
			return err
		}
	}

	args := cryptsetupArgs("--force-offline-reencrypt", "reencrypt", "--decrypt", "--header", header, "--key-file", "-", copied)

	if _, err := hostexec.Must(c.Passphrase, args...); err != nil {
		return err
	}

	// cryptsetup moves the plaintext to the start of the device
	return image.CopyRegion(copied, 0, plain, 0, c.PayloadSize, true)
}

// DecryptRegion reads and decrypts length bytes at payload offset off of the container as it
// sits in disk at base ("" and 0: its own image).
func (c *Container) DecryptRegion(off, length int64, disk string, base int64) ([]byte, error) {
	crypter, err := c.NewCrypter()

	if err != nil {
		return nil, err
	}

	// whole encryption sectors around the region (a file system's superblock is 1 KiB in)
	sector := int64(crypter.sector)
	start, end := off/sector*sector, (off+length+sector-1)/sector*sector
	encrypted, err := image.ReadAt(cmp.Or(disk, c.Path), base+c.DataOffset+start, end-start)

	if err != nil {
		return nil, err
	}

	decrypted, err := crypter.Crypt(start, encrypted, false)

	if err != nil {
		return nil, err
	}

	return decrypted[off-start : off-start+length], nil
}

// EncryptRegion encrypts plaintext into the payload at off (the inverse of DecryptRegion).
func (c *Container) EncryptRegion(off int64, plaintext []byte) error {
	crypter, err := c.NewCrypter()

	if err != nil {
		return err
	}

	encrypted, err := crypter.Crypt(off, plaintext, true)

	if err != nil {
		return err
	}

	return image.WriteAt(c.Path, c.DataOffset+off, encrypted)
}

func (c *Container) decryptTo(plain, disk string, base int64, move bool) error {
	crypter, err := c.NewCrypter()

	if err != nil {
		return c.DecryptWithCryptsetup(plain, disk, base)
	}

	if err := image.CreateSparse(plain, c.PayloadSize); err != nil {
		return err
	}

	job := conversion{
		crypter: crypter,
		src:     cmp.Or(disk, c.Path),
		srcBase: base + c.DataOffset,
		dst:     plain,
		size:    c.PayloadSize,
		move:    move,
	}

	return job.run()
}

// encryptPayload encrypts the plaintext into the container with the volume key, the parts of
// it that hold data only: a hole stays a hole, which reads back as noise through the cipher,
// as the unwritten parts of a fresh LUKS device do (luksFormat doesn't wipe), so a mostly
// empty multi-TiB volume costs only its data in tmpfs. File systems are made without
// assuming zeros (mkfs.ext4 -E nodiscard). Ciphers our code lacks go through cryptsetup.
func (c *Container) encryptPayload(plain, keyFile string) error {
	crypter, err := c.NewCrypter()

	if err != nil {
		return c.encryptWithCryptsetup(plain, keyFile)
	}

	job := conversion{
		crypter: crypter,
		encrypt: true,
		src:     plain,
		dst:     c.Path,
		dstBase: c.DataOffset,
		size:    c.PayloadSize,
	}

	return job.run()
}

// encryptWithCryptsetup has cryptsetup encrypt a scratch copy of the plaintext with the same
// volume key, then moves only the ciphertext into the container (all of the payload: the
// scratch copy is dense).
func (c *Container) encryptWithCryptsetup(plain, keyFile string) error {
	scratch := c.Path + ".scratch"

	defer os.Remove(scratch)

	if err := image.CopyRegion(plain, 0, scratch, 0, c.PayloadSize, true); err != nil {
		return err
	}

	if err := os.Truncate(scratch, c.PayloadSize+2*DataOffset); err != nil {
		return err
	}

	args := cryptsetupArgs("--force-offline-reencrypt", "reencrypt", "--encrypt", "--type", "luks2",
		"--cipher", c.Format.Cipher, "--key-size", strconv.Itoa(c.Format.KeyBits), "--sector-size", strconv.Itoa(c.Sector),
		"--volume-key-file", keyFile, "--pbkdf", "pbkdf2", "--pbkdf-force-iterations", "1000",
		"--reduce-device-size", strconv.FormatInt(2*DataOffset/512, 10)+"s", "--key-file", "-", scratch)

	if _, err := hostexec.Must([]byte("scratch"), args...); err != nil {
		return err
	}

	made, err := readSegment(scratch)

	if err != nil {
		return err
	}

	if made.offset != DataOffset || made.ivTweak != 0 {
		return fmt.Errorf("scratch encryption: unexpected segment %+v", made)
	}

	return image.CopyRegion(scratch, DataOffset, c.Path, c.DataOffset, c.PayloadSize, false)
}
