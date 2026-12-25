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

// cipherSpec is a dm-crypt cipher spec with 64-bit and with 32-bit ("plain") IVs.
type cipherSpec struct {
	plain64 string
	plain   string
}

// specs are the C tests' names of the modes.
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

// writeVectors writes lines "<mode> <sector_size> <start_iv> <keyhex> <plaintexthex>
// <ciphertexthex>" for luks_crypto_test: every mode and key size, every sector size, IVs at
// the edges (0, 2^32-1, 2^32+1, near 2^64: the wrap) and random ones.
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
		return nil // (not allowed)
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

// encrypt encrypts sector by sector, the k-th with IV sector start + k*(sector/512).
func encrypt(spec string, key, plain []byte, sector int, start uint64) ([]byte, error) {
	crypter, err := luks.NewSectorCipher(spec, key, sector)

	if err != nil {
		return nil, err
	}

	return crypter.CryptTweaked(0, start, plain, true)
}
