// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/xts"
)

// Crypter encrypts and decrypts parts of a payload using Go's AES (XTS from golang.org/x/crypto).
// This is for containers that are too large to be decrypted completely using cryptsetup. IVs work
// as in dm-crypt. The IV sector is in units of 512 bytes from the start of the payload, even if the
// encryption sectors are larger. For plain64 the IV is this number as 16 bytes in little-endian.
// plain truncates it to 32 bits, and essiv:sha256 encrypts it using AES with SHA-256(volume key) as
// the key. There are tests that compare the results with cryptsetup.
type Crypter struct {
	sector int
	iv     IVRule
	xts    *xts.Cipher  // XTS
	cbc    cipher.Block // CBC
}

// IVRule is how the IV gets calculated from the sector number.
type IVRule struct {
	Plain32 bool         // "plain": truncate the number to 32 bits
	ESSIV   cipher.Block // "essiv:sha256": encrypt the number with SHA-256(key) as the key
}

// NewSectorCipher returns a crypter for a dm-crypt cipher specification ("aes-xts-plain64",
// "aes-cbc-essiv:sha256", ...), a key and an encryption sector size.
func NewSectorCipher(spec string, key []byte, sector int) (*Crypter, error) {
	parts := strings.SplitN(spec, "-", 3)

	if len(parts) != 3 || parts[0] != "aes" {
		return nil, fmt.Errorf("crypter: unsupported cipher %s", spec)
	}

	crypter := &Crypter{sector: sector}

	if err := crypter.setMode(parts[1], key); err != nil {
		return nil, err
	}

	if err := crypter.setIV(parts[2], key); err != nil {
		return nil, err
	}

	if crypter.xts != nil && crypter.iv.ESSIV != nil {
		return nil, errors.New("crypter: XTS with ESSIV isn't supported")
	}

	return crypter, nil
}

func (cr *Crypter) setMode(mode string, key []byte) error {
	var err error

	switch mode {
	case "xts":
		cr.xts, err = xts.NewCipher(aes.NewCipher, key)
	case "cbc":
		cr.cbc, err = aes.NewCipher(key)
	default:
		err = fmt.Errorf("crypter: unsupported mode %s", mode)
	}

	return err
}

func (cr *Crypter) setIV(rule string, key []byte) error {
	var err error

	switch rule {
	case "plain64":
	case "plain":
		cr.iv.Plain32 = true
	case "essiv:sha256":
		hash := sha256.Sum256(key)
		cr.iv.ESSIV, err = aes.NewCipher(hash[:])
	default:
		err = fmt.Errorf("crypter: unsupported IV %s", rule)
	}

	return err
}

// NewCrypter returns a crypter for the container's cipher and volume key.
func (c *Container) NewCrypter() (*Crypter, error) {
	return NewSectorCipher(c.Format.Cipher, c.VolumeKey, c.Sector)
}

// CryptSector encrypts or decrypts one encryption sector. ivSector is the IV sector in units of 512
// bytes, including any iv_tweak.
func (cr *Crypter) CryptSector(dst, src []byte, ivSector uint64, encrypt bool) {
	if cr.iv.Plain32 {
		ivSector &= 0xffffffff
	}

	switch {
	case cr.xts == nil:
		cr.cryptCBC(dst, src, ivSector, encrypt)
	case encrypt:
		cr.xts.Encrypt(dst, src, ivSector)
	default:
		cr.xts.Decrypt(dst, src, ivSector)
	}
}

func (cr *Crypter) cryptCBC(dst, src []byte, ivSector uint64, encrypt bool) {
	iv := make([]byte, aes.BlockSize)

	binary.LittleEndian.PutUint64(iv, ivSector)

	if cr.iv.ESSIV != nil {
		cr.iv.ESSIV.Encrypt(iv, iv)
	}

	if encrypt {
		cipher.NewCBCEncrypter(cr.cbc, iv).CryptBlocks(dst, src)
	} else {
		cipher.NewCBCDecrypter(cr.cbc, iv).CryptBlocks(dst, src)
	}
}

// Crypt encrypts or decrypts data at offset off of the payload. Both have to be multiples of the
// encryption sector size.
func (cr *Crypter) Crypt(off int64, data []byte, encrypt bool) ([]byte, error) {
	return cr.CryptTweaked(off, 0, data, encrypt)
}

// CryptTweaked does the same as Crypt with a LUKS2 iv_tweak, which is added to each IV sector.
func (cr *Crypter) CryptTweaked(off int64, ivTweak uint64, data []byte, encrypt bool) ([]byte, error) {
	if off%int64(cr.sector) != 0 || len(data)%cr.sector != 0 {
		return nil, fmt.Errorf("crypter: %d+%d isn't sector-aligned", off, len(data))
	}

	out := make([]byte, len(data))

	for i := 0; i < len(data); i += cr.sector {
		cr.CryptSector(out[i:i+cr.sector], data[i:i+cr.sector], uint64(off+int64(i))/512+ivTweak, encrypt)
	}

	return out, nil
}
