// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"

	"volume-drivers.test/internal/targets/luks"
)

// cipherSpec is a dm-crypt cipher specification, with 64-bit and 32-bit ("plain") IVs.
type cipherSpec struct {
	plain64 string
	plain   string
}

// specs maps the names of modes used by the C tests.
var specs = map[string]cipherSpec{
	"xts":         {plain64: "aes-xts-plain64", plain: "aes-xts-plain"},
	"cbc-plain64": {plain64: "aes-cbc-plain64", plain: "aes-cbc-plain"},
	"cbc-essiv":   {plain64: "aes-cbc-essiv:sha256"},
}

var vectorKeys = []struct {
	mode string
	size int
}{
	{mode: "xts", size: 32},
	{mode: "xts", size: 64},
	{mode: "cbc-plain64", size: 16},
	{mode: "cbc-plain64", size: 24},
	{mode: "cbc-plain64", size: 32},
	{mode: "cbc-essiv", size: 16},
	{mode: "cbc-essiv", size: 24},
	{mode: "cbc-essiv", size: 32},
}

// writeVectors writes the test vectors for luks_crypto_test, as lines "<mode> <sector_size>
// <start_iv> <keyhex> <plaintexthex> <ciphertexthex>". These cover all modes, key sizes and sector
// sizes. The IVs are random or edge cases, i.e. 0, 2^32-1, 2^32+1, and close to 2^64 where it wraps
// around.
func writeVectors(w io.Writer, seed uint64) error {
	random := rand.New(rand.NewPCG(seed, 0x9e3779b97f4a7c15))

	for _, key := range vectorKeys {
		for _, sector := range []int{512, 1024, 2048, 4096} {
			for _, start := range []uint64{0, 1, 8, 128, 0xFFFFFFFF, 0x100000001, 0xFFFFFFFFFFFFFFF0, random.Uint64() >> 1} {
				if err := writeVector(w, random, key.mode, key.size, sector, start); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func writeVector(w io.Writer, random *rand.Rand, mode string, keySize, sector int, start uint64) error {
	key := generateBytes(random, keySize)

	if mode == "xts" && bytes.Equal(key[:keySize/2], key[keySize/2:]) {
		return nil // this combination isn't allowed
	}

	plain := generateBytes(random, sector*(1+random.IntN(3)))
	encrypted, err := encrypt(specs[mode].plain64, key, plain, sector, start)

	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(w, "%s %d %d %x %x %x\n", mode, sector, start, key, plain, encrypted)

	return err
}

func generateBytes(random *rand.Rand, n int) []byte {
	data := make([]byte, n)

	for i := range data {
		data[i] = byte(random.Uint32())
	}

	return data
}

// encrypt encrypts the sectors one by one, with sector k using the IV start + k*(sector/512).
func encrypt(spec string, key, plain []byte, sector int, start uint64) ([]byte, error) {
	crypter, err := luks.NewSectorCipher(spec, key, sector)

	if err != nil {
		return nil, err
	}

	return crypter.CryptTweaked(0, start, plain, true)
}
