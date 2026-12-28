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
	FUA        bool        // with Cached: the disk honours FUA; without it every power cut is as on a disk that ignores FUA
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
}

// Encrypted reports whether the volume sits on an encrypted block layer.
func (v *Volume) Encrypted() bool {
	return v.Enc.IsEncrypted()
}

// NewVolume prepares a disk on the selected encryption layer, attaches it to the VM,
// and mounts (and formats, if Windows-made) the file system at a fresh drive letter.
func (c *Ctx) NewVolume(spec VolumeSpec) *Volume {
	c.Expect(c.FS != nil, "NewVolume requires a file system under test")

	spec = c.completeSpec(spec)
	prepared := c.prepareDisk(spec)
	v := &Volume{
		c:         c,
		Spec:      spec,
		Enc:       spec.Enc,
		FS:        c.FS,
		Prepared:  prepared,
		Image:     prepared.Image,
		Container: prepared.Container,
		Letter:    c.NextLetter(),
	}

	if v.Container != nil {
		c.ProtectHeader(v.Container)
	}

	if spec.Cached {
		v.Cache = c.CacheDisk(spec.ID, v.Image, v.atom())
	}

	v.Plug()
	v.must(v.mount(true), "mounting")

	return v
}

// completeSpec fills in what the test has left open.
func (c *Ctx) completeSpec(spec VolumeSpec) VolumeSpec {
	if spec.DiskSector == 0 {
		spec.DiskSector = 512
	}

	if spec.Label == "" {
		spec.Label = strings.ToUpper(spec.ID)
	}

	if spec.Enc == nil {
		spec.Enc = c.Enc
	}

	caps := c.FS.Caps()
	spec.Label = fs.CutLabel(spec.Label)
	spec.Size = max(spec.Size, caps.MinSize)
	spec.HostMade = spec.HostMade || caps.HostOnly // (Windows can't format these)

	return spec
}

func (c *Ctx) prepareDisk(spec VolumeSpec) *enc.PreparedDisk {
	prepared, err := spec.Enc.PrepareDisk(enc.DiskRequest{
		WorkDir:    c.Work,
		Name:       c.Test.ID + "_" + spec.ID,
		Size:       spec.Size,
		DiskSector: spec.DiskSector,
		Label:      spec.Label,
		HostMade:   spec.HostMade,
		HostFiles:  spec.HostFiles,
		FS:         c.FS,
		LUKSFormat: spec.Format,
	})

	c.Must(err, "preparing %s volume %s", spec.Enc.Name(), spec.ID)

	if spec.Preallocate {
		c.Must(image.Preallocate(prepared.Image), "preallocating %s", prepared.Image)
	}

	return prepared
}

// atom is the size of the pieces that a power cut leaves whole on the disk.
func (v *Volume) atom() int {
	if v.Container == nil {
		return v.Spec.DiskSector
	}

	return max(v.Container.Sector, v.Spec.DiskSector)
}

func (v *Volume) diskOpts() DiskOpts {
	return DiskOpts{
		Sector:    v.Spec.DiskSector,
		NVMe:      v.Spec.NVMe,
		Removable: v.Spec.Removable,
		Cache:     v.Cache,
		FUA:       v.Spec.FUA,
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
	}
}

func (v *Volume) mount(initialize bool) error {
	mounted, err := v.Enc.Mount(v.c.Guest, v.mountTarget(initialize))

	if err != nil {
		return err
	}

	v.Number = mounted.VolumeNumber
	v.Output = mounted.Output

	return nil
}

func (v *Volume) must(err error, doing string) {
	v.c.Must(err, "%s %s (%s@%s)", doing, v.Spec.ID, v.FS.Name(), v.Enc.Name())
}

// Plug attaches the volume's disk to the guest VM.
func (v *Volume) Plug() {
	v.Disk = v.c.Attach(v.Spec.ID, v.Image, v.diskOpts())
}

// Unplug detaches the volume's disk from the guest VM (surprise removal if mounted).
func (v *Volume) Unplug() {
	v.c.Detach(v.Spec.ID)
}

// Insert plugs the volume's disk in and mounts it.
func (v *Volume) Insert() {
	v.Plug()
	v.Mount()
}

// Eject dismounts the volume and unplugs its disk.
func (v *Volume) Eject() {
	v.Unmount()
	v.Unplug()
}

// Rediscover locates the volume's disk number again after a VM reboot or power cut.
func (v *Volume) Rediscover() {
	v.Disk = v.c.DiskNumber(v.Spec.ID)
}

// Device returns the guest disk device identifier in winluks.exe syntax (e.g. "disk2").
func (v *Volume) Device() string {
	return fmt.Sprintf("disk%d", v.Disk)
}

// Mount makes the file system available at v.Letter.
func (v *Volume) Mount() {
	v.must(v.TryMount(), "mounting")
}

// TryMount is Mount that returns its error instead of failing the test (for mounts that may
// fail by design: the low-resources simulation).
func (v *Volume) TryMount() error {
	return v.mount(false)
}

// Unmount cleanly flushes and dismounts the file system from the guest.
func (v *Volume) Unmount() {
	v.must(v.TryUnmount(), "unmounting")
}

// TryUnmount is Unmount that returns its error instead of failing the test (for a volume
// that a probe of a known bug has corrupted: the caller unplugs it then).
func (v *Volume) TryUnmount() error {
	return v.Enc.Unmount(v.c.Guest, v.mountTarget(false))
}

// Remount unmounts and mounts the volume again so cached data is re-read from disk.
func (v *Volume) Remount() {
	v.Unmount()
	v.Mount()
}

// Path builds an absolute guest path on the volume (e.g. `P:\dir\file.txt`).
func (v *Volume) Path(rel string) string {
	return v.Letter + `:\` + rel
}

// Size returns the file system's usable byte size.
func (v *Volume) Size() int64 {
	n, err := v.Enc.ReadFSSize(v.Prepared)

	v.c.Must(err, "reading volume size of %s", v.Spec.ID)

	return n
}

// ExtractImage extracts/decrypts the plaintext file system image to a scratch file on the host.
// The caller is responsible for removing the returned file.
func (v *Volume) ExtractImage() string {
	return v.extractImage(false)
}

func (v *Volume) extractImage(move bool) string {
	out := v.c.Path(v.c.Test.ID + "_" + v.Spec.ID + "_fs.img")

	v.c.Must(v.Enc.ExtractFS(v.Prepared, out, move), "extracting file system image of %s", v.Spec.ID)

	return out
}

// ReadOnHost reads n plaintext bytes at offset off directly on the host (for multi-TiB volumes).
func (v *Volume) ReadOnHost(off, n int64) ([]byte, error) {
	return v.Enc.ReadFSRegion(v.Prepared, off, n)
}

// HostCheck extracts the file system image and verifies consistency with the host checker.
func (v *Volume) HostCheck() {
	img := v.ExtractImage()

	defer os.Remove(img)

	v.c.HostCheckFS(img, v.Spec.ID)
}

// HostCheckResult runs the host checker like HostCheck, but only returns what it found, for a known bug.
func (v *Volume) HostCheckResult() (bool, string) {
	img := v.ExtractImage()

	defer os.Remove(img)

	ok, out, err := v.c.FS.Check(img)

	v.c.Must(err, "checking %s", v.Spec.ID)

	return ok, out
}

// HostVerify runs the host checker and compares every file against expected (ignoring prefixes in ignore).
func (v *Volume) HostVerify(expected image.Tree, ignore ...string) {
	img := v.ExtractImage()

	defer os.Remove(img)

	v.hostVerify(img, expected, ignore...)
}

func (v *Volume) hostVerify(img string, expected image.Tree, ignore ...string) {
	v.c.HostCheckFS(img, v.Spec.ID)

	got := v.c.HostReadFS(img)
	diffs := image.CompareTrees(expected, got, ignore...)

	v.c.Expect(len(diffs) == 0, "%s: files read on host differ from expected: %s",
		v.Spec.ID, report.Head(strings.Join(diffs, "; "), 1500))
}

// LastCheck is HostCheck, then Done. The disk's data isn't copied for the check but moved, so that it
// isn't in memory twice. If the check fails, the file system's image is left in the work directory.
func (v *Volume) LastCheck() {
	img := v.extractImage(true)

	v.c.HostCheckFS(img, v.Spec.ID)

	_ = os.Remove(img)

	v.Done()
}

// LastVerify is HostVerify, then Done, as LastCheck does it.
func (v *Volume) LastVerify(expected image.Tree, ignore ...string) {
	img := v.extractImage(true)

	v.hostVerify(img, expected, ignore...)

	_ = os.Remove(img)

	v.Done()
}

// CheckOut has chkdsk (in the guest) and the host's checker look at the file system, which is dismounted
// and its disk unplugged in between.
func (v *Volume) CheckOut() {
	v.putAway()
	v.HostCheck()
}

func (v *Volume) putAway() {
	v.c.ExpectChkdsk(v.Letter)
	v.Eject()
}

// Finish is how most tests end: CheckOut and Done, with the data moved as in LastCheck.
func (v *Volume) Finish() {
	v.putAway()
	v.LastCheck()
}

// FinishWith is Finish, and the host has to find exactly the files of want.
func (v *Volume) FinishWith(want image.Tree) {
	v.putAway()
	v.LastVerify(want)
}

// Replace checks the volume and goes on with a new one of the same kind, under another letter.
func (v *Volume) Replace() {
	v.CheckOut()
	v.Done()

	*v = *v.c.NewVolume(v.Spec)
}

// Done verifies encryption-layer metadata integrity and deletes the disk image.
func (v *Volume) Done() {
	err := v.Enc.CheckIntegrity(v.Prepared)

	v.c.Expect(err == nil, "%s: encryption layer integrity check failed: %v", v.Spec.ID, err)
	v.c.DoneWith(v.Image)
}
