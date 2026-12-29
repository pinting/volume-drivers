// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"os"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/targets/luks"
)

// Functions of Ctx for LUKS, used by the LUKS tests and those for the lifecycle of LUKS volumes.

// CreateContainer creates a LUKS container with the default passphrase.
func (c *Ctx) CreateContainer(name string, f luks.Format, payload int64, plain string) *luks.Container {
	return c.CreateContainerWith(name, f, payload, plain, Passphrase)
}

// CreateContainerWith creates a LUKS container with a different passphrase.
func (c *Ctx) CreateContainerWith(name string, f luks.Format, payload int64, plain, pass string) *luks.Container {
	ct, err := luks.Create(name, c.Path(name+".luks"), []byte(pass), f, payload, plain)

	c.Must(err, "creating container %s", name)

	return ct
}

// CreatePatternContainer creates a LUKS container whose payload has blktest's units at generation
// 0.
func (c *Ctx) CreatePatternContainer(name string, f luks.Format, payload int64, seed uint64) *luks.Container {
	plain := c.Path(name + "_plain.img")

	c.Must(pattern.WriteImage(plain, payload, seed), "writing pattern image")

	defer os.Remove(plain)

	return c.CreateContainer(name, f, payload, plain)
}

// CreateFSContainer creates a LUKS container with a filesystem created on the host.
func (c *Ctx) CreateFSContainer(name string, f luks.Format, payload int64, fsys fs.FileSystem, files image.Files) *luks.Container {
	plain := c.Path(name + "_plain.img")

	defer os.Remove(plain)

	c.Must(fsys.Mkfs(plain, payload, fs.CutLabel(strings.ToUpper(name)), f.EncSector(), files), "making %s for %s", fsys.Windows(), name)

	return c.CreateContainer(name, f, payload, plain)
}

// ProtectHeader makes sure that the container's LUKS header doesn't get changed.
func (c *Ctx) ProtectHeader(ct *luks.Container) {
	c.Protect(ct.Name, ct.Path, 0, ct.DataOffset)
}

// RewriteHeader checks the current header, modifies its LUKS2 JSON, and protects the new version.
func (c *Ctx) RewriteHeader(ct *luks.Container, edit func(md map[string]any)) {
	c.checkProtected(ct.Path)
	c.Must(luks.RewriteJSON(ct.Path, edit), "rewriting LUKS2 header of %s", ct.Name)
	c.Protect(ct.Name+" (rewritten)", ct.Path, 0, ct.DataOffset)
}

// Decrypt decrypts the payload of a LUKS container to a file on the host.
func (c *Ctx) Decrypt(ct *luks.Container) string {
	out := c.Path(ct.Name + "_dec.img")

	c.Must(ct.DecryptTo(out, "", 0), "decrypting %s", ct.Name)

	return out
}

// Pass returns a pointer to a passphrase, for vm.WinluksOpts.
func Pass(s string) *string {
	return &s
}

// Opened describes a container that was opened with winluks.exe.
type Opened struct {
	Volume int
	Letter string
	Output string
}

var letterRE = regexp.MustCompile(` as ([A-Z]):`)

// Winluks runs winluks.exe in the guest, and returns its exit code and output.
func (c *Ctx) Winluks(args string, o vm.WinluksOpts) (int, string) {
	rc, out, err := c.Guest.Winluks(args, o)

	c.Must(err, "winluks %s", args)

	return rc, out
}

// Open opens a LUKS container, and fails the test if this doesn't work.
func (c *Ctx) Open(dev, pass, args string) Opened {
	rc, out := c.Winluks("open "+dev+" "+args, vm.WinluksOpts{Passphrase: &pass})

	c.Expect(rc == 0, "open %s %s: exit code %d, expected 0:\n%s", dev, args, rc, out)

	vol, ok := luks.ParseVolumeNumber(out)

	c.Expect(ok, "open %s: no volume number in:\n%s", dev, out)

	o := Opened{Volume: vol, Output: out}

	if l := letterRE.FindStringSubmatch(out); l != nil {
		o.Letter = l[1]
	}

	return o
}

// OpenExpecting runs "winluks open" and expects a specific error as the exit code.
func (c *Ctx) OpenExpecting(dev, pass, args string, wantRC int) string {
	got, out := c.Winluks("open "+dev+" "+args, vm.WinluksOpts{Passphrase: &pass})

	c.Expect(got == wantRC, "open %s %s: exit code %d, expected %d:\n%s", dev, args, got, wantRC, out)

	return out
}

// Close closes a WinLUKS volume normally.
func (c *Ctx) Close(target string) string {
	return c.CloseExpecting(target, false, 0)
}

// ForceClose closes a WinLUKS volume even if there are open files.
func (c *Ctx) ForceClose(target string) string {
	return c.CloseExpecting(target, true, 0)
}

// CloseExpecting runs "winluks close" and expects a specific exit code.
func (c *Ctx) CloseExpecting(target string, force bool, wantRC int) string {
	args := "close " + target

	if force {
		args += " --force"
	}

	got, out := c.Winluks(args, vm.WinluksOpts{})

	c.Expect(got == wantRC, "%s: exit code %d, expected %d:\n%s", args, got, wantRC, out)

	return out
}

// ReadStatus returns the output of "winluks status".
func (c *Ctx) ReadStatus() string {
	_, out := c.Winluks("status", vm.WinluksOpts{Timeout: 2 * time.Minute})

	return out
}

// NoneOpen returns whether there are no open containers according to "winluks status".
func (c *Ctx) NoneOpen() bool {
	return strings.Contains(c.ReadStatus(), "no containers are open")
}

// WaitNoneOpen fails the test if the driver still has an open container after timeout.
func (c *Ctx) WaitNoneOpen(timeout time.Duration, why string) {
	if !wait.Until(timeout, time.Second, c.NoneOpen) {
		c.ExpectNoneOpen(why)
	}
}

// ExpectNoneOpen fails the test if there are any open containers.
func (c *Ctx) ExpectNoneOpen(why string) {
	st := c.ReadStatus()

	c.Expect(strings.Contains(st, "no containers are open"), "%s:\n%s", why, st)
}
