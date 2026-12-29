// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package luks creates and reads LUKS containers on the host. This has to be independent of
// WinLUKS, so payloads are encrypted and decrypted using cryptsetup itself (offline reencrypt,
// without root). Otherwise a mistake in both the driver and our own encryption (units of IVs,
// ESSIV, sector sizes) wouldn't get noticed. For containers that are too large for this, Crypter
// decrypts parts of them using Go's AES, and there are tests that compare it with cryptsetup.
package luks

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// KDF contains the arguments for luksFormat or luksAddKey that select the key derivation for a key
// slot.
type KDF []string

// KDFs used by several tests.
var (
	// FastKDF is PBKDF2 with 1000 iterations, so that the tests don't take long.
	FastKDF = KDF{"--pbkdf", "pbkdf2", "--pbkdf-force-iterations", "1000"}
	// Argon2idSmall is a fast variant of Argon2id (64 MiB, 2 threads).
	Argon2idSmall = KDF{"--pbkdf", "argon2id", "--pbkdf-memory", "65536", "--pbkdf-force-iterations", "4", "--pbkdf-parallel", "2"}
)

// Format describes a container to be created by luksFormat.
type Format struct {
	Version int    // 1 or 2
	Cipher  string // aes-xts-plain64, aes-cbc-essiv:sha256, ...
	KeyBits int
	Sector  int    // encryption sector size for LUKS2, always 512 for LUKS1
	Hash    string // hash for the header and the AF splitter
	KDF     KDF    // only for LUKS2, nil means FastKDF
	Extra   []string
}

// LUKS2 returns a LUKS2 format that uses the fast KDF.
func LUKS2(cipher string, keyBits, sector int) Format {
	return Format{Version: 2, Cipher: cipher, KeyBits: keyBits, Sector: sector, Hash: "sha256"}
}

// LUKS1 returns a LUKS1 format.
func LUKS1(cipher string, keyBits int, hash string) Format {
	return Format{Version: 1, Cipher: cipher, KeyBits: keyBits, Sector: 512, Hash: hash}
}

// Default returns the format used by most tests, i.e. LUKS2 with AES-XTS-512 and 4096-byte sectors.
func Default() Format {
	return LUKS2("aes-xts-plain64", 512, 4096)
}

// WithKDF returns the format with a different KDF for the first key slot.
func (f Format) WithKDF(kdf KDF) Format {
	f.KDF = kdf

	return f
}

// WithExtra returns the format with additional arguments for luksFormat.
func (f Format) WithExtra(args ...string) Format {
	f.Extra = slices.Concat(f.Extra, args)

	return f
}

// Args returns the arguments for luksFormat.
func (f Format) Args() []string {
	args := []string{"--cipher", f.Cipher, "--key-size", strconv.Itoa(f.KeyBits), "--hash", f.Hash}

	if f.Version == 1 {
		return slices.Concat(args, []string{"--type", "luks1", "--pbkdf-force-iterations", "1000"}, f.Extra)
	}

	kdf := f.KDF

	if kdf == nil {
		kdf = FastKDF
	}

	return slices.Concat(args, []string{"--type", "luks2", "--sector-size", strconv.Itoa(f.Sector)}, kdf, f.Extra)
}

// EncSector returns the encryption sector size.
func (f Format) EncSector() int {
	if f.Version == 1 {
		return 512
	}

	return f.Sector
}

// PlainIVs returns whether the IVs only have 32 bits ("plain"), and so repeat every 2 TiB.
func (f Format) PlainIVs() bool {
	return strings.HasSuffix(f.Cipher, "-plain")
}

func (f Format) String() string {
	return fmt.Sprintf("LUKS%d %s-%d/%d", f.Version, f.Cipher, f.KeyBits, f.EncSector())
}
