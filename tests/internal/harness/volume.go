// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"os"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/targets/luks"
)

// VolumeSpec describes a file system volume to create on the active encryption layer.
type VolumeSpec struct {
	ID         string      // unique disk identifier within the test
	Size       int64       // file system payload size in bytes
	Format     luks.Format // encryption format when Enc is LUKS (zero = luks.Default())
	DiskSector int         // disk logical sector size (default 512)
	NVMe       bool        // attach as NVMe (TRIM, internal disk) instead of USB storage
	Removable  bool        // set USB removable-media bit
	Cached     bool        // serve through volatile-cache NBD server (power-cut tests)
	HostMade   bool        // format the file system on the host via FS.Mkfs
	HostFiles  image.Files // initial files populated during host-side Mkfs
	Label      string      // volume label (truncated to 11 chars)
	Enc        enc.Layer   // optional override (e.g. differential tests create an enc.None baseline)
	// Preallocate: the image takes its full size in the work directory and TRIM leaves it
	// allocated, so no write lands in a hole of the host's tmpfs (benchmarks)
	Preallocate bool
}

// Volume is a mounted (or mountable) file system volume backed by any enc.Layer.
type Volume struct {
	c         *Ctx
	Spec      VolumeSpec
	Enc       enc.Layer
	FS        fs.FileSystem
	Prepared  *enc.PreparedDisk
	Image     string           // host path to the backing disk image
	Container *luks.Container  // non-nil when backed by LUKS
	Cache     *nbdcache.Server // non-nil when Spec.Cached is true
	Disk      int              // guest disk number
	Letter    string           // assigned drive letter (e.g. "P")
	Number    int              // encryption-driver volume number (if applicable)
	Output    string           // last mount/open command output
	mounted   bool
}

// Encrypted reports whether the volume sits on an encrypted block layer.
func (v *Volume) Encrypted() bool { return v.Enc.Encrypted() }

// NewVolume prepares a disk on the selected encryption layer, attaches it to the VM,
// and mounts (and formats, if Windows-made) the file system at a fresh drive letter.
func (c *Ctx) NewVolume(spec VolumeSpec) *Volume {
	if c.FS == nil {
		c.Fatalf("NewVolume requires a file system under test")
	}
	if spec.DiskSector == 0 {
		spec.DiskSector = 512
	}
	if spec.Label == "" {
		spec.Label = strings.ToUpper(spec.ID)
	}
	if len(spec.Label) > 11 {
		spec.Label = spec.Label[:11]
	}
	if c.FS.Caps().HostOnly {
		spec.HostMade = true // Windows cannot format this file system
	}
	spec.Size = max(spec.Size, c.FS.Caps().MinSize)
	layer := spec.Enc
	if layer == nil {
		layer = c.Enc
	}

	req := enc.DiskRequest{
		WorkDir:    c.Work,
		Name:       c.Test.ID + "_" + spec.ID,
		Size:       spec.Size,
		DiskSector: spec.DiskSector,
		Label:      spec.Label,
		HostMade:   spec.HostMade,
		HostFiles:  spec.HostFiles,
		FS:         c.FS,
		LUKSFormat: spec.Format,
		Passphrase: Passphrase,
	}
	prepared, err := layer.PrepareDisk(req)
	c.Must(err, "preparing %s volume %s", layer.Name(), spec.ID)
	if spec.Preallocate {
		c.Must(image.Preallocate(prepared.Image), "preallocating %s", prepared.Image)
	}

	v := &Volume{
		c:         c,
		Spec:      spec,
		Enc:       layer,
		FS:        c.FS,
		Prepared:  prepared,
		Image:     prepared.Image,
		Container: prepared.Container,
		Letter:    c.Letter(),
	}
	if prepared.Container != nil {
		c.ProtectHeader(prepared.Container)
	}
	if spec.Cached {
		atom := spec.DiskSector
		if prepared.Container != nil {
			atom = max(prepared.Container.Sector, atom)
		}
		v.Cache = c.CacheDisk(spec.ID, v.Image, atom)
	}

	v.Plug()
	v.mountWithInit(true)
	return v
}

func (v *Volume) diskOpts() DiskOpts {
	return DiskOpts{
		Sector:    v.Spec.DiskSector,
		NVMe:      v.Spec.NVMe,
		Removable: v.Spec.Removable,
		Cache:     v.Cache,
		NoDiscard: v.Spec.Preallocate,
	}
}

func (v *Volume) mountTarget(initialize bool) enc.MountTarget {
	return enc.MountTarget{
		DiskNumber: v.Disk,
		Letter:     v.Letter,
		Label:      v.Spec.Label,
		HostMade:   v.Spec.HostMade,
		Initialize: initialize,
		FS:         v.FS,
		Passphrase: Passphrase,
	}
}

func (v *Volume) mountWithInit(initialize bool) {
	res, err := v.Enc.Mount(v.c.G, v.mountTarget(initialize))
	v.c.Must(err, "mounting %s (%s@%s)", v.Spec.ID, v.FS.Name(), v.Enc.Name())
	v.Number = res.VolumeNumber
	v.Output = res.Output
	v.mounted = true
}

// Plug attaches the volume's disk to the guest VM.
func (v *Volume) Plug() {
	v.Disk = v.c.Attach(v.Spec.ID, v.Image, v.diskOpts())
}

// Unplug detaches the volume's disk from the guest VM (surprise removal if mounted).
func (v *Volume) Unplug() {
	v.c.Detach(v.Spec.ID)
	v.mounted = false
}

// Rediscover locates the volume's disk number again after a VM reboot or power cut.
func (v *Volume) Rediscover() {
	v.Disk = v.c.DiskNumber(v.Spec.ID)
	v.mounted = !v.Encrypted()
}

// Dev returns the guest disk device identifier in winluks.exe syntax (e.g. "disk2").
func (v *Volume) Dev() string { return fmt.Sprintf("disk%d", v.Disk) }

// Mount makes the file system available at v.Letter.
func (v *Volume) Mount() { v.mountWithInit(false) }

// TryMount is Mount that returns its error instead of failing the test (for mounts that may
// fail by design: the low-resources simulation).
func (v *Volume) TryMount() error {
	res, err := v.Enc.Mount(v.c.G, v.mountTarget(false))
	if err != nil {
		return err
	}
	v.Number = res.VolumeNumber
	v.Output = res.Output
	v.mounted = true
	return nil
}

// Unmount cleanly flushes and dismounts the file system from the guest.
func (v *Volume) Unmount() {
	v.c.Must(v.Enc.Unmount(v.c.G, v.mountTarget(false)), "unmounting %s (%s@%s)", v.Spec.ID, v.FS.Name(), v.Enc.Name())
	v.mounted = false
}

// TryUnmount is Unmount that returns its error instead of failing the test (for a volume
// that a probe of a known bug has corrupted: the caller unplugs it then).
func (v *Volume) TryUnmount() error {
	if err := v.Enc.Unmount(v.c.G, v.mountTarget(false)); err != nil {
		return err
	}
	v.mounted = false
	return nil
}

// Remount unmounts and mounts the volume again so cached data is re-read from disk.
func (v *Volume) Remount() {
	v.Unmount()
	v.Mount()
}

// Path builds an absolute guest path on the volume (e.g. `P:\dir\file.txt`).
func (v *Volume) Path(rel string) string { return v.Letter + `:\` + rel }

// Size returns the file system's usable byte size.
func (v *Volume) Size() int64 {
	n, err := v.Enc.FSSize(v.Prepared)
	v.c.Must(err, "reading volume size of %s", v.Spec.ID)
	return n
}

// PlainImage extracts/decrypts the plaintext file system image to a scratch file on the host.
// The caller is responsible for removing the returned file.
func (v *Volume) PlainImage() string {
	out := v.c.Path(v.c.Test.ID + "_" + v.Spec.ID + "_fs.img")
	v.c.Must(v.Enc.ExtractFS(v.Prepared, out), "extracting file system image of %s", v.Spec.ID)
	return out
}

// HostRead reads n plaintext bytes at offset off directly on the host (for multi-TiB volumes).
func (v *Volume) HostRead(off, n int64) ([]byte, error) {
	return v.Enc.ReadFSRegion(v.Prepared, off, n)
}

// HostCheck extracts the file system image and verifies consistency with the host checker.
func (v *Volume) HostCheck() {
	img := v.PlainImage()
	defer os.Remove(img)
	v.c.HostCheckFS(img, v.Spec.ID)
}

// HostCheckResult runs the host checker like HostCheck, but only returns what it found, for a known bug.
func (v *Volume) HostCheckResult() (ok bool, out string) {
	img := v.PlainImage()
	defer os.Remove(img)
	ok, out, err := v.c.FS.Check(img)
	v.c.Must(err, "checking %s", v.Spec.ID)
	return ok, out
}

// HostVerify runs the host checker and compares every file against expected (ignoring prefixes in ignore).
func (v *Volume) HostVerify(expected image.Tree, ignore ...string) {
	img := v.PlainImage()
	defer os.Remove(img)
	v.c.HostCheckFS(img, v.Spec.ID)
	got := v.c.HostReadFS(img)
	diffs := image.Compare(expected, got, ignore...)
	v.c.Expect(len(diffs) == 0, "%s: files read on host differ from expected: %s",
		v.Spec.ID, report.Head(strings.Join(diffs, "; "), 1500))
}

// Done verifies encryption-layer metadata integrity and deletes the disk image.
func (v *Volume) Done() {
	v.c.Expect(v.Enc.CheckIntegrity(v.Prepared) == nil, "%s: encryption layer integrity check failed", v.Spec.ID)
	v.c.DoneWith(v.Image)
}
