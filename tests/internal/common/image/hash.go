// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package image

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

// HashRegion hashes length bytes at off (fewer if the file ends first).
func HashRegion(path string, off, length int64) (string, error) {
	f, err := os.Open(path)

	if err != nil {
		return "", err
	}

	defer f.Close()

	h := sha256.New()

	if _, err := io.Copy(h, io.NewSectionReader(f, off, length)); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// HashFile hashes a whole file.
func HashFile(path string) (string, error) {
	st, err := os.Stat(path)

	if err != nil {
		return "", err
	}

	return HashRegion(path, 0, st.Size())
}

// HashBytes hashes data (hex).
func HashBytes(b []byte) string {
	h := sha256.Sum256(b)

	return hex.EncodeToString(h[:])
}
