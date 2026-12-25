// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha3"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/luks"
)

// LUKS images for luks_user_test, made with the real cryptsetup (luksFormat, luksAddKey and
// luksDump work on plain files, no device mapper needed), plus edge cases made by editing
// cryptsetup's headers. Each "ok" image also gets a known plaintext, encrypted into the
// start of its payload with Go's AES, so the test checks the whole path from passphrase to
// plaintext.
//
// A manifest line is key=value pairs separated by spaces (binary values in hex).

var (
	fastArgon  = []string{"--pbkdf-memory", "32768", "--pbkdf-force-iterations", "4", "--pbkdf-parallel", "2"}
	fastPBKDF2 = []string{"--pbkdf-force-iterations", "1000"}
	pbkdf2     = append([]string{"--pbkdf", "pbkdf2"}, fastPBKDF2...)
	argon2id   = append([]string{"--pbkdf", "argon2id"}, fastArgon...)
	pass       = []byte("correct horse battery staple")
)

const ptLen = 256 * 1024

// kv is one manifest line, in order.
type kv []string

func (l kv) with(k string, v any) kv {
	return append(l, k+"="+fmt.Sprint(v))
}

// info is what an "ok" image's manifest lines say about its payload.
type info struct {
	version, sector int
	cipher          string
	offset, ivTweak int64
	ptSHA           string
}

func (i info) kv(withPayload bool) kv {
	l := kv{}.with("version", i.version)

	if withPayload {
		l = l.with("cipher", i.cipher).with("sector", i.sector).with("offset", i.offset).with("ivtweak", i.ivTweak).
			with("ptsha", i.ptSHA).with("ptlen", ptLen)
	}

	return l
}

type gen struct {
	dir      string
	manifest []string
}

func (g *gen) path(name string) string {
	return filepath.Join(g.dir, name)
}

func (g *gen) add(name, expect string, pw []byte, extra kv) {
	l := kv{"file=" + g.path(name), "expect=" + expect, "pass=" + hex.EncodeToString(pw)}
	g.manifest = append(g.manifest, strings.Join(append(l, extra...), " "))
}

func run(stdin []byte, argv ...string) (string, error) {
	r, err := hostexec.Must(stdin, argv...)

	return string(r.Stdout), err
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func (g *gen) format(name string, pw []byte, args ...string) string {
	p := g.path(name)
	_ = os.Remove(p)

	check(image.CreateSparse(p, 40<<20))

	_, err := run(pw, append(append([]string{"cryptsetup", "luksFormat", "--batch-mode", "--key-file", "-"}, args...), p)...)

	check(err)

	return p
}

// addKey adds newPW (cryptsetup reads the existing passphrase from --key-file, the new one
// from the positional file).
func addKey(p string, oldPW, newPW []byte, args ...string) {
	nf := p + ".newkey"

	check(os.WriteFile(nf, newPW, 0o600))

	defer os.Remove(nf)

	_, err := run(oldPW, append(append([]string{"cryptsetup", "luksAddKey", "--batch-mode", "--key-file", "-"}, args...), p, nf)...)

	check(err)
}

func volumeKey(p string, pw []byte) []byte {
	k, err := luks.DumpVolumeKey(p, pw, "")

	check(err)

	return k
}

func dumpJSON(p string) map[string]any {
	out, err := run(nil, "cryptsetup", "luksDump", "--dump-json-metadata", p)

	check(err)

	var md map[string]any

	check(json.Unmarshal([]byte(out), &md))

	return md
}

func num(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		var n int64

		fmt.Sscan(x, &n)

		return n
	}

	panic(fmt.Sprintf("not a number: %v", v))
}

// payloadInfo reads the cipher and payload layout from the image's header.
func payloadInfo(p string) info {
	h, err := image.ReadAt(p, 0, 592)

	check(err)

	if bytes.Equal(h[:8], []byte("LUKS\xba\xbe\x00\x02")) {
		seg := luks.GetObject(dumpJSON(p), "segments", "0")

		return info{version: 2, cipher: seg["encryption"].(string), sector: int(num(seg["sector_size"])),
			offset: num(seg["offset"]), ivTweak: num(seg["iv_tweak"])}
	}

	cstr := func(b []byte) string { return string(bytes.TrimRight(b, "\x00")) }

	return info{version: 1, cipher: cstr(h[8:40]) + "-" + cstr(h[40:72]), sector: 512,
		offset: int64(binary.BigEndian.Uint32(h[104:108])) * 512}
}

// writePayload encrypts a plaintext derived from seed into the payload and returns its SHA-256.
func writePayload(p string, in info, key []byte, seed string) string {
	pt := make([]byte, ptLen)
	sh := sha3.NewSHAKE256()

	sh.Write([]byte(seed))
	sh.Read(pt)

	cr, err := luks.NewSectorCipher(in.cipher, key, in.sector)

	check(err)

	ct, err := cr.CryptTweaked(0, uint64(in.ivTweak), pt, true)

	check(err)
	check(image.WriteAt(p, in.offset, ct))

	h := sha256.Sum256(pt)

	return hex.EncodeToString(h[:])
}

type okOpts struct {
	extraPW   [][]byte   // more passphrases
	extraArgs [][]string // their luksAddKey arguments
	extra     kv         // more manifest values
}

// ok makes an image that must open, with a payload to check.
func (g *gen) ok(name string, pw []byte, args []string, o okOpts) (string, []byte, info) {
	p := g.format(name, pw, args...)

	for i, e := range o.extraPW {
		addKey(p, pw, e, o.extraArgs[i]...)
	}

	key := volumeKey(p, pw)
	in := payloadInfo(p)
	in.ptSHA = writePayload(p, in, key, name)

	g.add(name, "ok", pw, append(append(kv{"key=" + hex.EncodeToString(key)}, in.kv(true)...), o.extra...))

	return p, key, in
}

// synth makes a LUKS2 image and then edits its metadata.
func (g *gen) synth(name, expect string, r luks.Rewriting, extra kv) {
	p := g.format(name, pass, pbkdf2...)
	key := volumeKey(p, pass)

	check(luks.Rewrite(p, r))

	if expect == "ok" {
		extra = append(kv{"key=" + hex.EncodeToString(key)}, extra...)
	}

	g.add(name, expect, pass, extra)
}

func set(path []string, k string, v any) func(md map[string]any) {
	return func(md map[string]any) { luks.GetObject(md, path...)[k] = v }
}

func luksImages(dir string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()

	check(os.MkdirAll(dir, 0o755))

	g := &gen{dir: dir}

	g.luks2Formats()
	g.keySlots()
	g.priorities()
	g.unknownToken()
	g.luks1Formats()
	g.unsupported()
	g.badMetadata()
	g.ivTweak()
	g.damagedHeaders()

	check(image.CreateSparse(g.path("zero.img"), 1<<20)) // not LUKS at all
	g.add("zero.img", "format", pass, nil)

	check(os.WriteFile(g.path("manifest.txt"), []byte(strings.Join(g.manifest, "\n")+"\n"), 0o644))
	fmt.Printf("%d test cases written to %s\n", len(g.manifest), g.path("manifest.txt"))

	return nil
}

// l1 and l2 are luksFormat's arguments for the two versions.
func l1(args ...string) []string {
	return slices.Concat([]string{"--type", "luks1"}, args, fastPBKDF2)
}

func l2(kdf []string, args ...string) []string {
	return slices.Concat([]string{"--type", "luks2"}, args, kdf)
}

// aesOf names a cipher, its key size and, for LUKS2, the sector size.
func aesOf(mode, keyBits, sector string) []string {
	a := []string{"--cipher", "aes-" + mode, "--key-size", keyBits}

	if sector != "" {
		a = append(a, "--sector-size", sector)
	}

	return a
}

// luks2Formats makes a LUKS2 image with each KDF, cipher and sector size.
func (g *gen) luks2Formats() {
	argon2i := append([]string{"--pbkdf", "argon2i"}, fastArgon...)
	hash := func(name string, args []string) []string { return append(args, "--hash", name) }

	g.ok("l2_argon2id_xts512_4k.img", pass, l2(argon2id, aesOf("xts-plain64", "512", "4096")...), okOpts{})
	g.ok("l2_argon2i_xts256_512.img", pass, l2(argon2i, aesOf("xts-plain64", "256", "512")...), okOpts{})
	g.ok("l2_pbkdf2_sha256_cbcessiv.img", pass, l2(pbkdf2, hash("sha256", aesOf("cbc-essiv:sha256", "256", "512"))...), okOpts{})
	g.ok("l2_pbkdf2_sha512_cbcplain64_4k.img", pass, l2(pbkdf2, hash("sha512", aesOf("cbc-plain64", "128", "4096"))...), okOpts{})
	g.ok("l2_pbkdf2_sha1_xts.img", pass, l2(pbkdf2, hash("sha1", aesOf("xts-plain64", "512", "2048"))...), okOpts{})
	g.ok("l2_xts512_1k.img", pass, l2(argon2id, aesOf("xts-plain64", "512", "1024")...), okOpts{})
	g.ok("l2_bigmeta.img", pass, l2(argon2id, "--luks2-metadata-size", "256k", "--luks2-keyslots-size", "4m", "--label", "BigMeta"),
		okOpts{extra: kv{"label=BigMeta"}})

	g.ok("l2_offset.img", pass, l2(pbkdf2, "--offset", "65536"), okOpts{})
	g.ok("l2_unicode_pass.img", []byte("pässwörd ✓"), l2(pbkdf2), okOpts{})
	g.ok("l2_empty_label_long_pass.img", bytes.Repeat([]byte("x"), 512), l2(pbkdf2), okOpts{})
}

func (g *gen) luks1Formats() {
	g.ok("l1_xts_sha256.img", pass, l1(append(aesOf("xts-plain64", "512", ""), "--hash", "sha256")...), okOpts{})
	g.ok("l1_cbcessiv_sha1.img", pass, l1(append(aesOf("cbc-essiv:sha256", "256", ""), "--hash", "sha1")...), okOpts{})
	g.ok("l1_cbcplain64_sha512.img", pass, l1(append(aesOf("cbc-plain64", "192", ""), "--hash", "sha512")...), okOpts{})
	g.ok("l1_xtsplain.img", pass, l1(append(aesOf("xts-plain", "256", ""), "--hash", "sha256")...), okOpts{})

	const multi = "l1_multikey.img"
	_, key, _ := g.ok(multi, pass, l1("--hash", "sha256"), okOpts{extraPW: [][]byte{second}, extraArgs: [][]string{fastPBKDF2}})

	g.add(multi, "ok", second, kv{keyIs(key), "slot_used=1", "version=1"})
	g.add(multi, "nokey", []byte("wrong"), nil)
}

var second, third = []byte("second"), []byte("third")

func keyIs(key []byte) string {
	return "key=" + hex.EncodeToString(key)
}

// keySlots: the other passphrases open too, wrong ones don't.
func (g *gen) keySlots() {
	const img = "l2_multikey.img"
	_, key, _ := g.ok(img, pass, l2(argon2id), okOpts{extraPW: [][]byte{second, third}, extraArgs: [][]string{pbkdf2, fastArgon}})

	g.add(img, "ok", second, kv{keyIs(key), "slot_used=1", "version=2"})
	g.add(img, "ok", third, kv{keyIs(key), "slot_used=2", "version=2"})
	g.add(img, "ok", third, kv{keyIs(key), "slot=2", "slot_used=2", "version=2"})
	g.add(img, "nokey", third, kv{"slot=0"})
	g.add(img, "nokey", []byte("wrong"), nil)
	g.add(img, "nokey", append(slices.Clone(pass), '\n'), nil) // the newline is part of the passphrase
	g.add(img, "nokey", []byte{}, nil)
}

// priorities: slots of priority 0 ("ignore") are skipped unless chosen; those of priority 2 go first.
func (g *gen) priorities() {
	const img = "l2_priority.img"
	p, key, in := g.ok(img, pass, l2(pbkdf2), okOpts{extraPW: [][]byte{second}, extraArgs: [][]string{pbkdf2}})

	check(luks.RewriteJSON(p, func(md map[string]any) {
		luks.GetObject(md, "keyslots", "0")["priority"] = 0
		luks.GetObject(md, "keyslots", "1")["priority"] = 2
	}))

	g.manifest = g.manifest[:len(g.manifest)-1] // (the first passphrase alone doesn't open it any more)

	g.add(img, "nokey", pass, nil)
	g.add(img, "ok", pass, append(kv{"slot=0", keyIs(key), "slot_used=0"}, in.kv(true)...))
	g.add(img, "ok", second, kv{keyIs(key), "slot_used=1", "version=2"})
}

// unknownToken: tokens of unknown types (systemd-tpm2) are ignored.
func (g *gen) unknownToken() {
	p, _, _ := g.ok("l2_token.img", pass, l2(pbkdf2), okOpts{})
	_, err := run([]byte(`{"type":"systemd-tpm2","keyslots":["0"],"tpm2-blob":"AAAA","tpm2-pcrs":[7],`+
		`"tpm2-policy-hash":"00","tpm2_pcrlock":false,"x":1.5e3}`), "cryptsetup", "token", "import", p)

	check(err)
}

// luks1Edit makes a LUKS1 image and then writes data over its header at off.
func (g *gen) luks1Edit(name, expect string, args []string, off int64, data []byte) {
	check(image.WriteAt(g.format(name, pass, args...), off, data))
	g.add(name, expect, pass, nil)
}

var segment = []string{"segments", "0"}

// unsupported makes images with ciphers and features that WinLUKS lacks. (The host kernel may lack serpent and twofish,
// too: these are AES headers edited.)
func (g *gen) unsupported() {
	name := func(s string) []byte { return append([]byte(s), make([]byte, 32-len(s))...) } // (as in the header)

	g.synth("l2_serpent.img", "unsupported", luks.Rewriting{Edit: set(segment, "encryption", "serpent-xts-plain64")}, nil)
	g.luks1Edit("l1_twofish.img", "unsupported", l1(aesOf("cbc-essiv:sha256", "256", "")...), 8, name("twofish"))
	g.luks1Edit("l1_ripemd.img", "unsupported", l1("--hash", "sha256"), 72, name("ripemd160"))
	g.synth("l2_reencrypt_req.img", "unsupported", luks.Rewriting{Edit: set([]string{"config"}, "requirements",
		map[string]any{"mandatory": []any{"online-reencrypt-v2"}})}, nil)

	integrity := func(t string) luks.Rewriting {
		return luks.Rewriting{Edit: set(segment, "integrity", map[string]any{"type": t, "journal_encryption": "none", "journal_integrity": "none"})}
	}

	g.synth("l2_integrity.img", "unsupported", integrity("hmac(sha256)"), nil)
	g.synth("l2_integrity_none.img", "ok", integrity("none"), kv{"version=2"})
	g.synth("l2_two_segments.img", "unsupported", luks.Rewriting{Edit: func(md map[string]any) {
		s0 := luks.GetObject(md, segment...)
		s1 := maps.Clone(s0)
		s0["size"] = "1048576"
		s1["offset"] = fmt.Sprint(num(s1["offset"]) + 1048576)
		luks.GetObject(md, "segments")["1"] = s1
	}}, nil)

	g.synth("l2_unknown_kdf.img", "nokey", luks.Rewriting{Edit: set([]string{"keyslots", "0", "kdf"}, "type", "scrypt")}, nil)
}

// badMetadata makes headers with a valid checksum that say what can't be.
func (g *gen) badMetadata() {
	g.luks1Edit("l1_bad_slot_state.img", "format", l1("--hash", "sha256"), 208+48, []byte{0x12, 0x34, 0x56, 0x78})
	g.synth("l2_bad_iv_tweak.img", "format", luks.Rewriting{Edit: func(md map[string]any) {
		s := luks.GetObject(md, segment...)
		s["sector_size"], s["iv_tweak"] = 4096, "1"
	}}, nil)

	g.synth("l2_bad_offset.img", "format", luks.Rewriting{Edit: set(segment, "offset", "4096")}, nil)
	g.synth("l2_area_oob.img", "format", luks.Rewriting{Edit: set([]string{"keyslots", "0", "area"}, "offset", "999999999999")}, nil)

	text := func(json string) luks.Rewriting { return luks.Rewriting{Raw: []byte(json)} }

	g.synth("l2_json_dupkey.img", "format", text(`{"config":{"json_size":"12288","json_size":"12288"}}`), nil)
	g.synth("l2_json_garbage.img", "format", text(`{"config":`), nil)
	g.synth("l2_json_deep.img", "format", text(strings.Repeat("[", 40)+strings.Repeat("]", 40)), nil)
}

// ivTweak: it is honoured (in 512-byte units, also with 4K sectors).
func (g *gen) ivTweak() {
	const img = "l2_iv_tweak.img"
	p := g.format(img, pass, l2(pbkdf2, "--sector-size", "4096")...)
	key := volumeKey(p, pass)

	check(luks.RewriteJSON(p, set(segment, "iv_tweak", "2048")))

	in := payloadInfo(p)
	in.ptSHA = writePayload(p, in, key, "tweak")

	g.add(img, "ok", pass, append(kv{keyIs(key)}, in.kv(true)...))
}

// damagedHeaders: LUKS2 has its header twice, and the newer of the good ones counts.
func (g *gen) damagedHeaders() {
	const primaryJSON, secondaryJSON = 4096 + 10, 16384 + 4096 + 10 // (damaged there, a header's checksum fails)
	p, _, _ := g.ok("l2_primary_corrupt.img", pass, l2(pbkdf2), okOpts{})

	check(luks.Corrupt(p, primaryJSON, 16))

	p, _, _ = g.ok("l2_primary_magic_gone.img", pass, l2(pbkdf2), okOpts{})

	check(luks.Corrupt(p, 0, 6))

	p, _, _ = g.ok("l2_secondary_corrupt.img", pass, l2(pbkdf2), okOpts{})

	check(luks.Corrupt(p, secondaryJSON, 16))

	p = g.format("l2_both_corrupt.img", pass, l2(pbkdf2)...)

	check(luks.Corrupt(p, primaryJSON, 16))
	check(luks.Corrupt(p, secondaryJSON, 16))
	g.add("l2_both_corrupt.img", "format", pass, nil)

	// a newer secondary is what an interrupted update leaves
	p, _, _ = g.ok("l2_newer_secondary.img", pass, l2(pbkdf2, "--label", "old"), okOpts{})
	label := "new"

	check(luks.Rewrite(p, luks.Rewriting{Secondary: true, SeqBump: 5, Label: &label}))

	g.manifest[len(g.manifest)-1] += " label=new"
}
