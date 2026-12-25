// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"crypto/rand"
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

// cryptsetupArgs is a command line of cryptsetupArgs with the suite's defaults.
func cryptsetupArgs(args ...string) []string {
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
	c := &Container{
		Name:        name,
		Path:        path,
		Passphrase:  pass,
		Format:      f,
		PayloadSize: payload,
		DataOffset:  DataOffset,
		Sector:      f.EncSector(),
		VolumeKey:   make([]byte, f.KeyBits/8),
	}

	_, _ = rand.Read(c.VolumeKey)
	keyFile := path + ".vk"

	if err := os.WriteFile(keyFile, c.VolumeKey, 0o600); err != nil {
		return nil, err
	}

	defer os.Remove(keyFile)

	if err := c.format(keyFile); err != nil {
		return nil, err
	}

	if err := c.readHeader(); err != nil {
		return nil, err
	}

	if plain != "" {
		if err := c.encryptPayload(plain, keyFile); err != nil {
			return nil, err
		}
	}

	return c, nil
}

func (c *Container) format(keyFile string) error {
	if err := image.CreateSparse(c.Path, c.TotalSize()); err != nil {
		return err
	}

	offset := "--offset"

	if c.IsLUKS1() {
		offset = "--align-payload"
	}

	args := cryptsetupArgs("luksFormat", "--key-file", "-", "--volume-key-file", keyFile,
		offset, strconv.FormatInt(c.DataOffset/512, 10))

	_, err := hostexec.Must(c.Passphrase, slices.Concat(args, c.Format.Args(), []string{c.Path})...)

	return err
}

// readHeader finds out what luksFormat has made.
func (c *Container) readHeader() error {
	uuid, err := image.ReadAt(c.Path, 168, 36)

	if err != nil {
		return err
	}

	c.UUID = string(uuid)

	if c.IsLUKS1() {
		return nil
	}

	made, err := readSegment(c.Path)

	if err != nil {
		return err
	}

	if made.offset != c.DataOffset {
		return fmt.Errorf("%s: payload at %d, wanted %d", c.Path, made.offset, c.DataOffset)
	}

	c.Sector = made.sector

	return nil
}

// AddKey adds a key slot: newKey (a file) unlocks it; extra: luksAddKey arguments.
func (c *Container) AddKey(newKeyFile string, extra ...string) error {
	_, err := hostexec.Must(c.Passphrase, slices.Concat(cryptsetupArgs("luksAddKey", "--key-file", "-"), extra, []string{c.Path, newKeyFile})...)

	return err
}

// BackupHeader writes the header to a file (a detached header).
func (c *Container) BackupHeader(file string) error {
	_ = os.Remove(file)
	_, err := hostexec.Must(nil, cryptsetupArgs("luksHeaderBackup", c.Path, "--header-backup-file", file)...)

	return err
}

// Dump is cryptsetup's luksDump of the container.
func (c *Container) Dump() (string, error) {
	r, err := hostexec.Must(nil, "cryptsetup", "luksDump", c.Path)

	return string(r.Stdout), err
}

// Cryptsetup runs cryptsetup with the suite's defaults on the container, the passphrase on stdin.
func Cryptsetup(stdin []byte, args ...string) error {
	_, err := hostexec.Must(stdin, cryptsetupArgs(args...)...)

	return err
}
