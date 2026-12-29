// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"bytes"
	"crypto/sha3"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/luks"
)

// caseValues contains one line of the manifest, in order.
type caseValues []string

func (v caseValues) with(key string, value any) caseValues {
	return append(v, key+"="+fmt.Sprint(value))
}

// payload contains what the manifest says about the payload of a good image.
type payload struct {
	version  int
	cipher   string
	sector   int
	offset   int64
	ivTweak  int64
	checksum string
}

func (p payload) getValues() caseValues {
	return caseValues{}.
		with("version", p.version).
		with("cipher", p.cipher).
		with("sector", p.sector).
		with("offset", p.offset).
		with("ivtweak", p.ivTweak).
		with("ptsha", p.checksum).
		with("ptlen", plainSize)
}

// addedKey is an additional passphrase and the arguments for luksAddKey.
type addedKey struct {
	passphrase []byte
	args       string
}

// goodOptions is for images that should open.
type goodOptions struct {
	passphrase []byte // nil means mainPassphrase
	added      []addedKey
	values     caseValues // additional values
}

// imageSet creates images and their manifest. Its methods panic if something goes wrong, see check.
type imageSet struct {
	dir      string
	manifest []string
}

func (s *imageSet) path(name string) string {
	return filepath.Join(s.dir, name)
}

func (s *imageSet) addCase(name, expected string, passphrase []byte, more caseValues) {
	values := caseValues{}.
		with("file", s.path(name)).
		with("expect", expected).
		with("pass", hex.EncodeToString(passphrase))

	s.manifest = append(s.manifest, strings.Join(append(values, more...), " "))
}

// addGood adds an image that should open, with a payload to be checked.
func (s *imageSet) addGood(name, args string, opts goodOptions) (string, []byte) {
	passphrase := opts.passphrase

	if passphrase == nil {
		passphrase = mainPassphrase
	}

	path := s.formatImage(name, passphrase, args)

	for _, added := range opts.added {
		addKey(path, passphrase, added)
	}

	key := readVolumeKey(path, passphrase)
	content := readPayload(path)
	content.checksum = writePayload(path, content, key, name)

	s.addCase(name, "ok", passphrase, slices.Concat(caseValues{formatKey(key)}, content.getValues(), opts.values))

	return path, key
}

// addEdited creates a LUKS2 image and then modifies its metadata.
func (s *imageSet) addEdited(name, expected string, edit luks.Rewriting, more caseValues) {
	path := s.formatImage(name, mainPassphrase, luks2)
	key := readVolumeKey(path, mainPassphrase)

	check(luks.Rewrite(path, edit))

	if expected == "ok" {
		more = append(caseValues{formatKey(key)}, more...)
	}

	s.addCase(name, expected, mainPassphrase, more)
}

// addEditedLUKS1 creates a LUKS1 image and then overwrites part of its header with data.
func (s *imageSet) addEditedLUKS1(name, expected string, offset int64, data []byte) {
	path := s.formatImage(name, mainPassphrase, luks1+" --cipher aes-cbc-essiv:sha256 --key-size 256 --hash sha256")

	check(image.WriteAt(path, offset, data))

	s.addCase(name, expected, mainPassphrase, nil)
}

func (s *imageSet) formatImage(name string, passphrase []byte, args string) string {
	path := s.path(name)
	_ = os.Remove(path)

	check(image.CreateSparse(path, 40<<20))

	runCryptsetup(passphrase, "luksFormat --batch-mode --key-file - "+args, path)

	return path
}

// check panics if there's an error, which createImages then returns. Otherwise most of the code
// here would be error handling.
func check(err error) {
	if err != nil {
		panic(err)
	}
}

func runCryptsetup(stdin []byte, args string, paths ...string) []byte {
	result, err := hostexec.Must(stdin, slices.Concat([]string{"cryptsetup"}, strings.Fields(args), paths)...)

	check(err)

	return result.Stdout
}

func addKey(path string, passphrase []byte, added addedKey) {
	file := path + ".newkey"

	check(os.WriteFile(file, added.passphrase, 0o600))

	defer os.Remove(file)

	runCryptsetup(passphrase, "luksAddKey --batch-mode --key-file - "+added.args, path, file)
}

func readVolumeKey(path string, passphrase []byte) []byte {
	key, err := luks.DumpVolumeKey(path, passphrase, "")

	check(err)

	return key
}

func formatKey(key []byte) string {
	return "key=" + hex.EncodeToString(key)
}

// readPayload reads the cipher and the layout of the payload from the image's header.
func readPayload(path string) payload {
	header, err := image.ReadAt(path, 0, 592)

	check(err)

	if !bytes.HasPrefix(header, []byte("LUKS\xba\xbe\x00\x02")) {
		return payload{
			version: 1,
			cipher:  readText(header[8:40]) + "-" + readText(header[40:72]),
			sector:  512,
			offset:  int64(binary.BigEndian.Uint32(header[104:108])) * 512,
		}
	}

	var metadata map[string]any

	check(json.Unmarshal(runCryptsetup(nil, "luksDump --dump-json-metadata", path), &metadata))

	data := luks.GetObject(metadata, segment...)

	return payload{
		version: 2,
		cipher:  data["encryption"].(string),
		sector:  int(parseNumber(data["sector_size"])),
		offset:  parseNumber(data["offset"]),
		ivTweak: parseNumber(data["iv_tweak"]),
	}
}

func readText(field []byte) string {
	return string(bytes.TrimRight(field, "\x00"))
}

// parseNumber parses a number in the LUKS2 metadata, where 64-bit ones are strings.
func parseNumber(value any) int64 {
	if number, ok := value.(float64); ok {
		return int64(number)
	}

	number, err := strconv.ParseInt(value.(string), 10, 64)

	check(err)

	return number
}

// writePayload generates a plaintext from seed, writes it encrypted to the payload, and returns its
// SHA-256.
func writePayload(path string, content payload, key []byte, seed string) string {
	plain := sha3.SumSHAKE256([]byte(seed), plainSize)
	crypter, err := luks.NewSectorCipher(content.cipher, key, content.sector)

	check(err)

	encrypted, err := crypter.CryptTweaked(0, uint64(content.ivTweak), plain, true)

	check(err)
	check(image.WriteAt(path, content.offset, encrypted))

	return image.HashBytes(plain)
}
