// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/targets/luks"
)

// VolumeSpec describes a volume to create on the current encryption layer.
type VolumeSpec struct {
	ID         string      // ID of the disk, unique within the test
	Size       int64       // size of the filesystem in bytes
	Format     luks.Format // LUKS format, defaults to luks.Default()
	DiskSector int         // logical sector size of the disk, defaults to 512
	NVMe       bool        // attach it as an NVMe disk (internal, with TRIM) rather than a USB one
	Removable  bool        // set the removable bit of the USB disk
	Cached     bool        // use an NBD server with a volatile cache, for tests that cut the power
	FUA        bool        // with Cached: the disk supports FUA; otherwise a power cut is as for a disk that ignores it
	HostMade   bool        // format it on the host using FS.Mkfs
	HostFiles  image.Files // files to add when formatting on the host
	Label      string      // volume label, truncated to 11 characters
	Enc        enc.Layer   // overrides the layer, e.g. for a baseline without encryption
	// Preallocate allocates all of the image, and keeps it allocated after a TRIM. This is for
	// benchmarks, so that writes never go to a hole in the host's tmpfs.
	Preallocate bool
}

// Volume is a volume with a filesystem on any encryption layer, whether it's mounted or not.
type Volume struct {
	c         *Ctx
	Spec      VolumeSpec
	Enc       enc.Layer
	FS        fs.FileSystem
	Prepared  *enc.PreparedDisk
	Image     string           // path of the disk image on the host
	Container *luks.Container  // nil if it doesn't use LUKS
	Cache     *nbdcache.Server // nil unless Spec.Cached is set
	Disk      int              // disk number in the guest
	Letter    string           // drive letter, e.g. "P"
	Number    int              // volume number in the encryption driver, if there is one
	Output    string           // output of the last command for mounting or opening it
}

// Encrypted returns whether the volume is encrypted.
func (v *Volume) Encrypted() bool {
	return v.Enc.IsEncrypted()
}

// NewVolume creates a disk with the selected encryption layer, attaches it to the VM, and mounts
// the filesystem at a new drive letter. Unless this was done on the host it also formats the
// volume.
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

// completeSpec fills in the defaults for anything that the test hasn't specified.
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
	spec.HostMade = spec.HostMade || caps.HostOnly // Windows can't format these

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

// atom returns the size of the pieces that are always written completely when the power is cut.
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

// Plug attaches the volume's disk to the VM.
func (v *Volume) Plug() {
	v.Disk = v.c.Attach(v.Spec.ID, v.Image, v.diskOpts())
}

// TryPlug does the same as Plug for a disk that can lose its power before Windows has found it.
func (v *Volume) TryPlug(timeout time.Duration) error {
	disk, err := v.c.TryAttach(v.Spec.ID, v.Image, v.diskOpts(), timeout)
	v.Disk = disk

	return err
}

// Unplug detaches the volume's disk from the VM. If it's still mounted, this is a surprise removal for
// USB disks. For NVMe disks Windows gets asked first, and refuses if the volume is in use.
func (v *Volume) Unplug() {
	v.c.Detach(v.Spec.ID)
}

// UnplugDead does the same as Unplug after the simulated power cut of a mounted disk, see DetachDead.
func (v *Volume) UnplugDead() {
	asked, err := v.c.VM.DetachDead(v.Spec.ID)

	if asked > 1 {
		v.c.Logf("Windows had to be asked %d times to let go of %s:\n%s", asked, v.Spec.ID, v.c.RecentDeviceEvents())
	}

	v.c.Must(err, "detaching %s", v.Spec.ID)
}

// Insert attaches the volume's disk and mounts it.
func (v *Volume) Insert() {
	v.Plug()
	v.Mount()
}

// Eject dismounts the volume and detaches its disk.
func (v *Volume) Eject() {
	v.Unmount()
	v.Unplug()
}

// Rediscover gets the volume's disk number again after the VM has been restarted or had its power
// cut.
func (v *Volume) Rediscover() {
	v.Disk = v.c.DiskNumber(v.Spec.ID)
}

// Device returns the name of the disk in the guest as used by winluks.exe, e.g. "disk2".
func (v *Volume) Device() string {
	return fmt.Sprintf("disk%d", v.Disk)
}

// Mount mounts the filesystem at v.Letter.
func (v *Volume) Mount() {
	v.must(v.TryMount(), "mounting")
}

// TryMount is like Mount, but returns an error rather than failing the test. This is for mounts
// that are allowed to fail, such as when simulating low resources.
func (v *Volume) TryMount() error {
	return v.mount(false)
}

// Unmount flushes and dismounts the filesystem normally.
func (v *Volume) Unmount() {
	v.must(v.TryUnmount(), "unmounting")
}

// TryUnmount is like Unmount, but returns an error rather than failing the test. This is for
// volumes corrupted by a known bug, which the caller then unplugs.
func (v *Volume) TryUnmount() error {
	return v.Enc.Unmount(v.c.Guest, v.mountTarget(false))
}

// Remount unmounts the volume and mounts it again, so that cached data gets read from disk.
func (v *Volume) Remount() {
	v.Unmount()
	v.Mount()
}

// Path returns the absolute path in the guest of a file on the volume, e.g. `P:\dir\file.txt`.
func (v *Volume) Path(rel string) string {
	return v.Letter + `:\` + rel
}

// Size returns the size of the filesystem in bytes.
func (v *Volume) Size() int64 {
	n, err := v.Enc.ReadFSSize(v.Prepared)

	v.c.Must(err, "reading volume size of %s", v.Spec.ID)

	return n
}

// ExtractImage copies the filesystem to a file on the host, decrypting it if necessary. The caller
// has to delete the file.
func (v *Volume) ExtractImage() string {
	return v.extractImage(false)
}

func (v *Volume) extractImage(move bool) string {
	out := v.c.Path(v.c.Test.ID + "_" + v.Spec.ID + "_fs.img")

	v.c.Must(v.Enc.ExtractFS(v.Prepared, out, move), "extracting file system image of %s", v.Spec.ID)

	return out
}

// ReadOnHost reads n bytes of plaintext at off on the host, without copying the volume (for ones of
// several TiB).
func (v *Volume) ReadOnHost(off, n int64) ([]byte, error) {
	return v.Enc.ReadFSRegion(v.Prepared, off, n)
}

// HostCheck extracts the filesystem and checks it on the host.
func (v *Volume) HostCheck() {
	img := v.ExtractImage()

	defer os.Remove(img)

	v.c.HostCheckFS(img, v.Spec.ID)
}

// HostCheckResult does the same as HostCheck but returns the result, for known bugs.
func (v *Volume) HostCheckResult() (bool, string) {
	img := v.ExtractImage()

	defer os.Remove(img)

	ok, out, err := v.c.FS.Check(img)

	v.c.Must(err, "checking %s", v.Spec.ID)

	return ok, out
}

// HostVerify does the same as HostCheck, and also compares all files with expected, ignoring those
// with the prefixes in ignore.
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

// LastCheck does the same as HostCheck followed by Done. It moves the disk's data rather than
// copying it, so that it's not in memory twice. If the check fails the filesystem's image is left
// in the work directory.
func (v *Volume) LastCheck() {
	img := v.extractImage(true)

	v.c.HostCheckFS(img, v.Spec.ID)

	_ = os.Remove(img)

	v.Done()
}

// LastVerify does the same as HostVerify followed by Done, moving the data like LastCheck.
func (v *Volume) LastVerify(expected image.Tree, ignore ...string) {
	img := v.extractImage(true)

	v.hostVerify(img, expected, ignore...)

	_ = os.Remove(img)

	v.Done()
}

// CheckOut checks the filesystem using chkdsk in the guest, dismounts it and unplugs the disk, and
// then checks it on the host.
func (v *Volume) CheckOut() {
	v.putAway()
	v.HostCheck()
}

func (v *Volume) putAway() {
	v.c.ExpectChkdsk(v.Letter)
	v.Eject()
}

// Finish does the same as CheckOut followed by Done, moving the data like LastCheck. Most tests end
// with this.
func (v *Volume) Finish() {
	v.putAway()
	v.LastCheck()
}

// FinishWith does the same as Finish, and also checks that the files are exactly those in want.
func (v *Volume) FinishWith(want image.Tree) {
	v.putAway()
	v.LastVerify(want)
}

// Replace checks the volume and replaces it with a new one of the same type, which has a different
// drive letter.
func (v *Volume) Replace() {
	v.CheckOut()
	v.Done()

	*v = *v.c.NewVolume(v.Spec)
}

// Done checks that the metadata of the encryption layer hasn't been damaged, and deletes the disk
// image.
func (v *Volume) Done() {
	err := v.Enc.CheckIntegrity(v.Prepared)

	v.c.Expect(err == nil, "%s: encryption layer integrity check failed: %v", v.Spec.ID, err)
	v.c.DoneWith(v.Image)
}
