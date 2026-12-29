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

// cryptChunk is the unit for converting sparse payloads. If a chunk contains any data all of it is
// converted.
const cryptChunk = 64 << 10

// DecryptTo decrypts the payload to plain, which is a sparse image. disk is the image containing
// the container at offset base, or "" and 0 for its own one. We decrypt using the volume key, which
// we know, and our own code, which crypt_test compares with cryptsetup. Chunks that have never been
// written are left out, so that an almost empty volume only takes up a little space in the tmpfs.
// These are all zeroes, which is never the result of encrypting data. If our code doesn't support
// the cipher we use cryptsetup.
func (c *Container) DecryptTo(plain, disk string, base int64) error {
	return c.decryptTo(plain, disk, base, false)
}

// MoveTo does the same as DecryptTo, but frees the container's data at the same time so that it's
// not in memory twice. The header is kept. If the cipher requires cryptsetup the data is copied
// instead.
func (c *Container) MoveTo(plain string) error {
	return c.decryptTo(plain, "", 0, true)
}

// DecryptWithCryptsetup does the same as DecryptTo using cryptsetup (offline reencrypt --decrypt).
// This needs space for a copy of the image, a decrypted one that isn't sparse, and the result.
func (c *Container) DecryptWithCryptsetup(plain, disk string, base int64) error {
	copied, header := plain+".container", plain+".hdr"
	_ = os.Remove(copied)
	_ = os.Remove(header)

	defer os.Remove(copied)
	defer os.Remove(header)

	if err := image.CopyRegion(cmp.Or(disk, c.Path), base, copied, 0, c.TotalSize(), true); err != nil {
		return err
	}

	// offline reencryption of LUKS1 needs a loop device, so convert it to LUKS2, which only changes
	// the metadata
	if c.IsLUKS1() {
		if _, err := hostexec.Must(nil, cryptsetupArgs("convert", "--type", "luks2", copied)...); err != nil {
			return err
		}
	}

	args := cryptsetupArgs("--force-offline-reencrypt", "reencrypt", "--decrypt", "--header", header, "--key-file", "-", copied)

	if _, err := hostexec.Must(c.Passphrase, args...); err != nil {
		return err
	}

	// cryptsetup has moved the plaintext to the start of the device
	return image.CopyRegion(copied, 0, plain, 0, c.PayloadSize, true)
}

// DecryptRegion decrypts length bytes at offset off of the payload. disk is the image containing
// the container at offset base, or "" and 0 for its own one.
func (c *Container) DecryptRegion(off, length int64, disk string, base int64) ([]byte, error) {
	crypter, err := c.NewCrypter()

	if err != nil {
		return nil, err
	}

	// round to whole encryption sectors, as for instance the superblock of ext4 is at 1 KiB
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

// EncryptRegion encrypts plaintext and writes it at offset off of the payload, i.e. the opposite of
// DecryptRegion.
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

// encryptPayload encrypts the plaintext and writes it to the container, using the volume key. It
// only does this for the parts that contain data. A hole stays a hole, which decrypts to random
// data, like the unused parts of a new LUKS device (luksFormat doesn't wipe it). This way, an
// almost empty volume of several TiB only takes up as much space in the tmpfs as its data. For this
// reason filesystems have to be created without relying on zeroes (mkfs.ext4 -E nodiscard). If our
// code doesn't support the cipher we use cryptsetup.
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

// encryptWithCryptsetup makes cryptsetup encrypt a temporary copy of the plaintext with the same
// volume key, and then moves only the ciphertext to the container. As the copy isn't sparse this is
// all of the payload.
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
