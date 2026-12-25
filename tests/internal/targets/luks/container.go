// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
)

// DataOffset is where every container's payload starts (16 MiB, room for the LUKS2
// headers and key slots).
const DataOffset = 16 * image.MiB

// cryptsetup is a command line of cryptsetup with the suite's defaults.
func cryptsetup(args ...string) []string {
	return append([]string{"cryptsetup", "--batch-mode", "--disable-locks"}, args...)
}

// Container is a LUKS container image whose header luksFormat wrote and whose payload
// cryptsetup encrypted.
type Container struct {
	Name        string
	Path        string
	Passphrase  []byte // or the key file content
	Format      Format
	PayloadSize int64
	DataOffset  int64
	UUID        string
	Sector      int    // encryption sector size as cryptsetup recorded it
	VolumeKey   []byte // known since we chose it
}

// TotalSize is the image size.
func (c *Container) TotalSize() int64 {
	return c.DataOffset + c.PayloadSize
}

// IsLUKS1 tells the header version.
func (c *Container) IsLUKS1() bool {
	return c.Format.Version == 1
}

// Create makes the container; plain (a plaintext payload image, may be "") becomes its
// encrypted content, otherwise the payload stays unencrypted zeroes (as after luksFormat).
func Create(name, path string, pass []byte, f Format, payload int64, plain string) (*Container, error) {
	c := &Container{Name: name, Path: path, Passphrase: pass, Format: f, PayloadSize: payload, DataOffset: DataOffset}
	c.VolumeKey = make([]byte, f.KeyBits/8)
	_, _ = rand.Read(c.VolumeKey)
	vk := path + ".vk"

	if err := os.WriteFile(vk, c.VolumeKey, 0o600); err != nil {
		return nil, err
	}

	defer os.Remove(vk)

	if err := image.CreateSparse(path, c.TotalSize()); err != nil {
		return nil, err
	}

	off := []string{"--offset", strconv.FormatInt(c.DataOffset/512, 10)}

	if c.IsLUKS1() {
		off = []string{"--align-payload", strconv.FormatInt(c.DataOffset/512, 10)}
	}

	args := slices.Concat(cryptsetup("luksFormat", "--key-file", "-", "--volume-key-file", vk), off, f.Args(), []string{path})

	if _, err := hostexec.Must(pass, args...); err != nil {
		return nil, err
	}

	if c.IsLUKS1() {
		c.Sector = 512
	} else {
		seg, err := segment0(path)

		if err != nil {
			return nil, err
		}

		if seg.offset != c.DataOffset {
			return nil, fmt.Errorf("%s: payload at %d, wanted %d", path, seg.offset, c.DataOffset)
		}

		c.Sector = seg.sector
	}

	hdr, err := image.ReadAt(path, 0, 208)

	if err != nil {
		return nil, err
	}

	c.UUID = string(hdr[168:204])

	if plain != "" {
		if err := c.encryptPayload(plain, vk); err != nil {
			return nil, err
		}
	}

	return c, nil
}

type segInfo struct {
	offset  int64
	sector  int
	ivTweak int64
}

func segment0(path string, extra ...string) (segInfo, error) {
	r, err := hostexec.Must(nil, slices.Concat([]string{"cryptsetup", "luksDump", "--dump-json-metadata"}, extra, []string{path})...)

	if err != nil {
		return segInfo{}, err
	}

	var md struct {
		Segments map[string]struct {
			Offset     string `json:"offset"`
			SectorSize int    `json:"sector_size"`
			IVTweak    string `json:"iv_tweak"`
		} `json:"segments"`
	}

	if err := json.Unmarshal(r.Stdout, &md); err != nil {
		return segInfo{}, fmt.Errorf("luksDump JSON: %w", err)
	}

	s, ok := md.Segments["0"]

	if !ok {
		return segInfo{}, fmt.Errorf("%s: no segment 0", path)
	}

	o, _ := strconv.ParseInt(s.Offset, 10, 64)
	t, _ := strconv.ParseInt(s.IVTweak, 10, 64)

	return segInfo{offset: o, sector: s.SectorSize, ivTweak: t}, nil
}

// cryptChunk is the granule of the sparse payload conversions: what lies in one is converted
// whole if any of it holds data.
const cryptChunk = 64 << 10

// payloadRanges calls fn with the chunk-aligned runs of the payload (offsets from its start)
// that hold data in path, where the payload starts at base.
func (c *Container) payloadRanges(path string, base int64, fn func(off, n int64) error) error {
	next := int64(0) // runs can share a chunk: convert it once

	return image.VisitData(path, base, c.PayloadSize, func(off, n int64) error {
		start := max(next, (off-base)&^(cryptChunk-1))
		end := min(c.PayloadSize, (off-base+n+cryptChunk-1)&^(cryptChunk-1))

		if start >= end {
			return nil
		}

		next = end

		return fn(start, end-start)
	})
}

// convert reads the payload runs that hold data from src (payload at srcBase), en- or
// decrypts them and writes them to dst (payload at dstBase); skip leaves out chunks, move frees
// what has been converted in src.
func (c *Container) convert(cr *Crypter, src string, srcBase int64, dst string, dstBase int64, encrypt bool,
	skip func([]byte) bool, move bool) error {
	mode := os.O_RDONLY

	if move {
		mode = os.O_RDWR
	}

	in, err := os.OpenFile(src, mode, 0)

	if err != nil {
		return err
	}

	defer in.Close()

	out, err := os.OpenFile(dst, os.O_RDWR, 0)

	if err != nil {
		return err
	}

	defer out.Close()

	buf := make([]byte, 4<<20)

	return c.payloadRanges(src, srcBase, func(off, length int64) error {
		for end := off + length; off < end; {
			n := min(int64(len(buf)), end-off)

			if k, err := in.ReadAt(buf[:n], srcBase+off); int64(k) < n {
				return fmt.Errorf("%s is shorter than the container (at %d): %v", src, srcBase+off+int64(k), err)
			}

			for i := int64(0); i < n; i += cryptChunk {
				chunk := buf[i:min(n, i+cryptChunk)]

				if skip != nil && skip(chunk) {
					continue
				}

				res, err := cr.Crypt(off+i, chunk, encrypt)

				if err != nil {
					return err
				}

				if _, err := out.WriteAt(res, dstBase+off+i); err != nil {
					return err
				}
			}

			if move {
				if err := image.PunchHole(in, srcBase+off, n); err != nil {
					return err
				}
			}

			off += n
		}

		return nil
	})
}

// encryptPayload encrypts the plaintext into the container with the volume key, the parts of
// it that hold data only: a hole stays a hole, which reads back as noise through the cipher,
// as the unwritten parts of a fresh LUKS device do (luksFormat doesn't wipe), so a mostly
// empty multi-TiB volume costs only its data in tmpfs. File systems are made without
// assuming zeros (mkfs.ext4 -E nodiscard). Ciphers our code lacks go through cryptsetup.
func (c *Container) encryptPayload(plain, vk string) error {
	cr, err := c.NewCrypter()

	if err != nil {
		return c.encryptWithCryptsetup(plain, vk)
	}

	return c.convert(cr, plain, 0, c.Path, c.DataOffset, true, nil, false)
}

// encryptWithCryptsetup has cryptsetup encrypt a scratch copy of the plaintext with the same
// volume key, then moves only the ciphertext into the container (all of the payload: the
// scratch copy is dense).
func (c *Container) encryptWithCryptsetup(plain, vk string) error {
	scratch := c.Path + ".scratch"

	defer os.Remove(scratch)

	if err := image.CopyRegion(plain, 0, scratch, 0, c.PayloadSize, true); err != nil {
		return err
	}

	if err := os.Truncate(scratch, c.PayloadSize+2*DataOffset); err != nil {
		return err
	}

	args := cryptsetup("--force-offline-reencrypt", "reencrypt", "--encrypt", "--type", "luks2",
		"--cipher", c.Format.Cipher, "--key-size", strconv.Itoa(c.Format.KeyBits), "--sector-size", strconv.Itoa(c.Sector),
		"--volume-key-file", vk, "--pbkdf", "pbkdf2", "--pbkdf-force-iterations", "1000",
		"--reduce-device-size", strconv.FormatInt(2*DataOffset/512, 10)+"s", "--key-file", "-", scratch)

	if _, err := hostexec.Must([]byte("scratch"), args...); err != nil {
		return err
	}

	seg, err := segment0(scratch)

	if err != nil {
		return err
	}

	if seg.offset != DataOffset || seg.ivTweak != 0 {
		return fmt.Errorf("scratch encryption: unexpected segment %+v", seg)
	}

	return image.CopyRegion(scratch, DataOffset, c.Path, c.DataOffset, c.PayloadSize, false)
}

// DecryptTo decrypts the payload into plain, a sparse image; disk/base: where the container
// sits ("" and 0: its own image). It decrypts with the volume key it knows (the cipher code
// that crypt_test checks against cryptsetup) and leaves out what was never written (an
// all-zero chunk of ciphertext, which no written data encrypts to), so a mostly empty
// volume costs little tmpfs; ciphers that code lacks go through cryptsetup.
func (c *Container) DecryptTo(plain, disk string, base int64) error {
	return c.decryptTo(plain, disk, base, false)
}

// MoveTo is DecryptTo that frees the container's data as it goes, so that it isn't in memory twice;
// the header stays. (Not for the ciphers that go through cryptsetup: those are copied.)
func (c *Container) MoveTo(plain string) error {
	return c.decryptTo(plain, "", 0, true)
}

func (c *Container) decryptTo(plain, disk string, base int64, move bool) error {
	if disk == "" {
		disk = c.Path
	}

	cr, err := c.NewCrypter()

	if err != nil {
		return c.DecryptWithCryptsetup(plain, disk, base)
	}

	if err := image.CreateSparse(plain, c.PayloadSize); err != nil {
		return err
	}

	return c.convert(cr, disk, base+c.DataOffset, plain, 0, false, image.IsZero, move)
}

// DecryptWithCryptsetup is DecryptTo by cryptsetup (offline reencrypt --decrypt): an image
// copy, a dense decrypted one and the result.
func (c *Container) DecryptWithCryptsetup(plain, disk string, base int64) error {
	if disk == "" {
		disk = c.Path
	}

	tmp, hdr := plain+".container", plain+".hdr"
	_ = os.Remove(tmp)
	_ = os.Remove(hdr)

	defer os.Remove(tmp)
	defer os.Remove(hdr)

	if err := image.CopyRegion(disk, base, tmp, 0, c.TotalSize(), true); err != nil {
		return err
	}

	if c.IsLUKS1() { // offline LUKS1 reencryption needs a loop device: convert (metadata only)
		if _, err := hostexec.Must(nil, cryptsetup("convert", "--type", "luks2", tmp)...); err != nil {
			return err
		}
	}

	args := cryptsetup("--force-offline-reencrypt", "reencrypt", "--decrypt", "--header", hdr, "--key-file", "-", tmp)

	if _, err := hostexec.Must(c.Passphrase, args...); err != nil {
		return err
	}

	// cryptsetup moves the plaintext to the start of the device
	return image.CopyRegion(tmp, 0, plain, 0, c.PayloadSize, true)
}

// AddKey adds a key slot: newKey (a file) unlocks it; extra: luksAddKey arguments.
func (c *Container) AddKey(newKeyFile string, extra ...string) error {
	_, err := hostexec.Must(c.Passphrase, slices.Concat(cryptsetup("luksAddKey", "--key-file", "-"), extra, []string{c.Path, newKeyFile})...)

	return err
}

// HeaderBackup writes the header to a file (a detached header).
func (c *Container) HeaderBackup(file string) error {
	_ = os.Remove(file)
	_, err := hostexec.Must(nil, cryptsetup("luksHeaderBackup", c.Path, "--header-backup-file", file)...)

	return err
}

// Dump is cryptsetup's luksDump of the container.
func (c *Container) Dump() (string, error) {
	r, err := hostexec.Must(nil, "cryptsetup", "luksDump", c.Path)

	return string(r.Stdout), err
}

// Cryptsetup runs cryptsetup with the suite's defaults on the container, the passphrase on stdin.
func Cryptsetup(stdin []byte, args ...string) error {
	_, err := hostexec.Must(stdin, cryptsetup(args...)...)

	return err
}
