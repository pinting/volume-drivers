// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/luks"
)

// This creates the LUKS images for luks_user_test. Most are made with cryptsetup, as luksFormat,
// luksAddKey and luksDump work on normal files and don't need the device mapper. For the edge cases
// we modify the headers that it wrote. The payload of each image that should open starts with a
// known plaintext, which was encrypted using Go's AES. This way the test covers everything from the
// passphrase to the plaintext.
//
// Each line of the manifest consists of key=value pairs separated by spaces, with binary values in
// hex.

const plainSize = 256 * 1024 // size of the plaintext at the start of the payload

// Arguments for cryptsetup for both versions, with KDFs that take next to no time.
const (
	fastPBKDF2 = " --pbkdf-force-iterations 1000"
	fastArgon  = " --pbkdf-memory 32768 --pbkdf-force-iterations 4 --pbkdf-parallel 2"
	pbkdf2     = " --pbkdf pbkdf2" + fastPBKDF2
	argon2i    = " --pbkdf argon2i" + fastArgon
	argon2id   = " --pbkdf argon2id" + fastArgon

	luks1        = "--type luks1" + fastPBKDF2
	luks2        = "--type luks2" + pbkdf2
	luks2Argon2i = "--type luks2" + argon2i
	luks2Argon2  = "--type luks2" + argon2id
)

var (
	mainPassphrase   = []byte("correct horse battery staple")
	secondPassphrase = []byte("second")
	thirdPassphrase  = []byte("third")

	segment = []string{"segments", "0"} // the part of the LUKS2 metadata that describes the payload
)

func createImages(dir string) (err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("%v", failure)
		}
	}()

	check(os.MkdirAll(dir, 0o755))

	s := &imageSet{dir: dir}

	s.addLUKS2Formats()
	s.addKeySlots()
	s.addPriorities()
	s.addUnknownToken()
	s.addLUKS1Formats()
	s.addUnsupported()
	s.addBadMetadata()
	s.addTweak()
	s.addDamagedHeaders()

	check(image.CreateSparse(s.path("zero.img"), 1<<20)) // this isn't LUKS at all

	s.addCase("zero.img", "format", mainPassphrase, nil)

	manifest := s.path("manifest.txt")

	check(os.WriteFile(manifest, []byte(strings.Join(s.manifest, "\n")+"\n"), 0o644))

	fmt.Printf("%d test cases written to %s\n", len(s.manifest), manifest)

	return nil
}

// addLUKS2Formats adds a LUKS2 image for each KDF, cipher and sector size.
func (s *imageSet) addLUKS2Formats() {
	for _, format := range []struct {
		name string
		args string
	}{
		{"l2_argon2id_xts512_4k.img", luks2Argon2 + " --cipher aes-xts-plain64 --key-size 512 --sector-size 4096"},
		{"l2_argon2i_xts256_512.img", luks2Argon2i + " --cipher aes-xts-plain64 --key-size 256 --sector-size 512"},
		{"l2_pbkdf2_sha256_cbcessiv.img", luks2 + " --cipher aes-cbc-essiv:sha256 --key-size 256 --sector-size 512 --hash sha256"},
		{"l2_pbkdf2_sha512_cbcplain64_4k.img", luks2 + " --cipher aes-cbc-plain64 --key-size 128 --sector-size 4096 --hash sha512"},
		{"l2_pbkdf2_sha1_xts.img", luks2 + " --cipher aes-xts-plain64 --key-size 512 --sector-size 2048 --hash sha1"},
		{"l2_xts512_1k.img", luks2Argon2 + " --cipher aes-xts-plain64 --key-size 512 --sector-size 1024"},
		{"l2_offset.img", luks2 + " --offset 65536"},
	} {
		s.addGood(format.name, format.args, goodOptions{})
	}

	s.addGood("l2_bigmeta.img", luks2Argon2+" --luks2-metadata-size 256k --luks2-keyslots-size 4m --label BigMeta",
		goodOptions{values: caseValues{"label=BigMeta"}})

	s.addGood("l2_unicode_pass.img", luks2, goodOptions{passphrase: []byte("pässwörd ✓")})
	s.addGood("l2_empty_label_long_pass.img", luks2, goodOptions{passphrase: bytes.Repeat([]byte("x"), 512)})
}

func (s *imageSet) addLUKS1Formats() {
	s.addGood("l1_xts_sha256.img", luks1+" --cipher aes-xts-plain64 --key-size 512 --hash sha256", goodOptions{})
	s.addGood("l1_cbcessiv_sha1.img", luks1+" --cipher aes-cbc-essiv:sha256 --key-size 256 --hash sha1", goodOptions{})
	s.addGood("l1_cbcplain64_sha512.img", luks1+" --cipher aes-cbc-plain64 --key-size 192 --hash sha512", goodOptions{})
	s.addGood("l1_xtsplain.img", luks1+" --cipher aes-xts-plain --key-size 256 --hash sha256", goodOptions{})

	const name = "l1_multikey.img"
	_, key := s.addGood(name, luks1+" --hash sha256", goodOptions{
		added: []addedKey{{passphrase: secondPassphrase, args: fastPBKDF2}},
	})

	s.addCase(name, "ok", secondPassphrase, caseValues{formatKey(key), "slot_used=1", "version=1"})
	s.addCase(name, "nokey", []byte("wrong"), nil)
}

// addKeySlots checks that the other passphrases work as well, and that wrong ones don't.
func (s *imageSet) addKeySlots() {
	const name = "l2_multikey.img"
	_, key := s.addGood(name, luks2Argon2, goodOptions{
		added: []addedKey{
			{passphrase: secondPassphrase, args: pbkdf2},
			{passphrase: thirdPassphrase, args: fastArgon},
		},
	})

	s.addCase(name, "ok", secondPassphrase, caseValues{formatKey(key), "slot_used=1", "version=2"})
	s.addCase(name, "ok", thirdPassphrase, caseValues{formatKey(key), "slot_used=2", "version=2"})
	s.addCase(name, "ok", thirdPassphrase, caseValues{formatKey(key), "slot=2", "slot_used=2", "version=2"})
	s.addCase(name, "nokey", thirdPassphrase, caseValues{"slot=0"})
	s.addCase(name, "nokey", []byte("wrong"), nil)
	s.addCase(name, "nokey", append(slices.Clone(mainPassphrase), '\n'), nil) // the newline is part of the passphrase
	s.addCase(name, "nokey", []byte{}, nil)
}

// addPriorities checks that slots with priority 0 ("ignore") are only used if selected, and that
// those with priority 2 are tried first.
func (s *imageSet) addPriorities() {
	const name = "l2_priority.img"
	path := s.formatImage(name, mainPassphrase, luks2)

	addKey(path, mainPassphrase, addedKey{passphrase: secondPassphrase, args: pbkdf2})

	key := readVolumeKey(path, mainPassphrase)
	content := readPayload(path)
	content.checksum = writePayload(path, content, key, name)

	check(luks.RewriteJSON(path, func(metadata map[string]any) {
		luks.GetObject(metadata, "keyslots", "0")["priority"] = 0
		luks.GetObject(metadata, "keyslots", "1")["priority"] = 2
	}))

	s.addCase(name, "nokey", mainPassphrase, nil)
	s.addCase(name, "ok", mainPassphrase, append(caseValues{"slot=0", formatKey(key), "slot_used=0"}, content.getValues()...))
	s.addCase(name, "ok", secondPassphrase, caseValues{formatKey(key), "slot_used=1", "version=2"})
}

// addUnknownToken checks that tokens of unknown types (systemd-tpm2) are ignored.
func (s *imageSet) addUnknownToken() {
	const token = `{"type":"systemd-tpm2","keyslots":["0"],"tpm2-blob":"AAAA","tpm2-pcrs":[7],` +
		`"tpm2-policy-hash":"00","tpm2_pcrlock":false,"x":1.5e3}`

	path, _ := s.addGood("l2_token.img", luks2, goodOptions{})

	runCryptsetup([]byte(token), "token import", path)
}

// addUnsupported adds images with ciphers and features that WinLUKS doesn't support. The host's
// kernel might not support serpent and twofish either, so these are modified AES headers.
func (s *imageSet) addUnsupported() {
	twofish, ripemd := make([]byte, 32), make([]byte, 32) // as in the header

	copy(twofish, "twofish")
	copy(ripemd, "ripemd160")

	s.addEditedLUKS1("l1_twofish.img", "unsupported", 8, twofish)
	s.addEditedLUKS1("l1_ripemd.img", "unsupported", 72, ripemd)

	requirements := map[string]any{"mandatory": []any{"online-reencrypt-v2"}}

	s.addEdited("l2_serpent.img", "unsupported", setField(segment, "encryption", "serpent-xts-plain64"), nil)
	s.addEdited("l2_reencrypt_req.img", "unsupported", setField([]string{"config"}, "requirements", requirements), nil)
	s.addEdited("l2_integrity.img", "unsupported", setIntegrity("hmac(sha256)"), nil)
	s.addEdited("l2_integrity_none.img", "ok", setIntegrity("none"), caseValues{"version=2"})
	s.addEdited("l2_two_segments.img", "unsupported", luks.Rewriting{Edit: splitSegment}, nil)
	s.addEdited("l2_unknown_kdf.img", "nokey", setField([]string{"keyslots", "0", "kdf"}, "type", "scrypt"), nil)
}

func setIntegrity(kind string) luks.Rewriting {
	return setField(segment, "integrity", map[string]any{
		"type":               kind,
		"journal_encryption": "none",
		"journal_integrity":  "none",
	})
}

func splitSegment(metadata map[string]any) {
	first := luks.GetObject(metadata, segment...)
	second := maps.Clone(first)
	first["size"] = "1048576"
	second["offset"] = fmt.Sprint(parseNumber(second["offset"]) + 1048576)
	luks.GetObject(metadata, "segments")["1"] = second
}

// addBadMetadata adds headers with a valid checksum but impossible contents.
func (s *imageSet) addBadMetadata() {
	unaligned := luks.Rewriting{Edit: func(metadata map[string]any) {
		data := luks.GetObject(metadata, segment...)
		data["sector_size"] = 4096
		data["iv_tweak"] = "1"
	}}

	s.addEditedLUKS1("l1_bad_slot_state.img", "format", 208+48, []byte{0x12, 0x34, 0x56, 0x78})
	s.addEdited("l2_bad_iv_tweak.img", "format", unaligned, nil)
	s.addEdited("l2_bad_offset.img", "format", setField(segment, "offset", "4096"), nil)
	s.addEdited("l2_area_oob.img", "format", setField([]string{"keyslots", "0", "area"}, "offset", "999999999999"), nil)

	for name, text := range map[string]string{
		"l2_json_dupkey.img":  `{"config":{"json_size":"12288","json_size":"12288"}}`,
		"l2_json_garbage.img": `{"config":`,
		"l2_json_deep.img":    strings.Repeat("[", 40) + strings.Repeat("]", 40),
	} {
		s.addEdited(name, "format", luks.Rewriting{Raw: []byte(text)}, nil)
	}
}

// addTweak checks that the tweak is used. It's in units of 512 bytes, even with 4K sectors.
func (s *imageSet) addTweak() {
	const name = "l2_iv_tweak.img"
	path := s.formatImage(name, mainPassphrase, luks2+" --sector-size 4096")
	key := readVolumeKey(path, mainPassphrase)

	check(luks.Rewrite(path, setField(segment, "iv_tweak", "2048")))

	content := readPayload(path)
	content.checksum = writePayload(path, content, key, "tweak")

	s.addCase(name, "ok", mainPassphrase, append(caseValues{formatKey(key)}, content.getValues()...))
}

// addDamagedHeaders tests the two copies of the LUKS2 header, of which the newest valid one should
// be used.
func (s *imageSet) addDamagedHeaders() {
	// damage at these offsets makes the header's checksum fail
	const (
		primaryJSON   = 4096 + 10
		secondaryJSON = 16384 + 4096 + 10
	)

	path, _ := s.addGood("l2_primary_corrupt.img", luks2, goodOptions{})

	check(luks.Corrupt(path, primaryJSON, 16))

	path, _ = s.addGood("l2_primary_magic_gone.img", luks2, goodOptions{})

	check(luks.Corrupt(path, 0, 6))

	path, _ = s.addGood("l2_secondary_corrupt.img", luks2, goodOptions{})

	check(luks.Corrupt(path, secondaryJSON, 16))

	const both = "l2_both_corrupt.img"
	path = s.formatImage(both, mainPassphrase, luks2)

	check(luks.Corrupt(path, primaryJSON, 16))
	check(luks.Corrupt(path, secondaryJSON, 16))

	s.addCase(both, "format", mainPassphrase, nil)

	// an interrupted update leaves a newer secondary header
	label := "new"
	path, _ = s.addGood("l2_newer_secondary.img", luks2+" --label old", goodOptions{values: caseValues{"label=new"}})

	check(luks.Rewrite(path, luks.Rewriting{Secondary: true, SeqBump: 5, Label: &label}))
}

func setField(path []string, key string, value any) luks.Rewriting {
	return luks.Rewriting{Edit: func(metadata map[string]any) { luks.GetObject(metadata, path...)[key] = value }}
}
