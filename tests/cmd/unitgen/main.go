// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command unitgen creates the input for the C unit tests in tests/unit. The expected values are
// from other implementations, and don't depend on the C code in WinLUKS. We use cryptsetup for
// headers and keys, and Go's AES along with XTS from golang.org/x/crypto for ciphertext.
//
//	unitgen crypto-vectors [SEED]  test vectors for luks_crypto_test (stdout)
//	unitgen selftest               luks/src/common/luks_selftest_vectors.h (stdout)
//	unitgen luks-images DIR        LUKS images and manifest.txt for luks_user_test
package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
)

var errUsage = errors.New("usage: unitgen crypto-vectors [SEED] | selftest | luks-images DIR")

func main() {
	err := run(os.Args[1:])

	if err == nil {
		return
	}

	fmt.Fprintln(os.Stderr, "unitgen:", err)

	if errors.Is(err, errUsage) {
		os.Exit(2)
	}

	os.Exit(1)
}

func run(args []string) error {
	switch {
	case len(args) == 1 && args[0] == "crypto-vectors":
		return writeVectors(os.Stdout, 1234)
	case len(args) == 2 && args[0] == "crypto-vectors":
		seed, err := strconv.ParseUint(args[1], 10, 64)

		if err != nil {
			return errUsage
		}

		return writeVectors(os.Stdout, seed)
	case len(args) == 1 && args[0] == "selftest":
		return writeSelftest(os.Stdout)
	case len(args) == 2 && args[0] == "luks-images":
		return createImages(args[1])
	default:
		return errUsage
	}
}
