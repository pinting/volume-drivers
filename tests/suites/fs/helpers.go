// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package fs holds the tests of the file system layer: a file system (the one selected
// with --fs) on a volume of the stack under test (--stack: on WinLUKS, or on a plain disk
// as the baseline). They use harness.Volume only, so the same test runs on either stack
// and on any file system; tests of WinLUKS' own behaviour with a mounted file system
// (close, removal, sleep) are marked as having no plain variant.
package fs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
)

const (
	MiB = 1 << 20
	GiB = 1 << 30
	TiB = 1 << 40
	pw  = harness.Passphrase
)

func journaled(c fs.Caps) bool   { return c.Journaled }
func acls(c fs.Caps) bool        { return c.ACLs }
func pagingFiles(c fs.Caps) bool { return c.PagingFiles }

// hostFiles is files for a host-made file system, or nil when the host tools can't add any.
func hostFiles(c *harness.Ctx, f image.Files) image.Files {
	if !c.FS.Caps().HostFiles {
		return nil
	}
	return f
}

// fileSet is n files of assorted sizes (and a unicode name) from the run's seed.
func fileSet(c *harness.Ctx, stream uint64, sizes ...int) image.Files {
	f := image.Files{}
	for i, s := range sizes {
		f[fmt.Sprintf("f%02d_%d.bin", i, s)] = pattern.Bytes(c.Seed, stream+uint64(i), s)
	}
	f["ünicöde_日本.txt"] = []byte("Linux → Windows\r\n")
	return f
}

// expectFiles checks files on the volume against their contents.
func expectFiles(c *harness.Ctx, v *harness.Volume, files image.Files, what string) {
	for name, h := range files.Tree() {
		c.Expect(c.SHA(v.Path(name)) == h, "%s: %s reads back wrong", what, name)
	}
}

// expectTree compares a guest directory with a tree.
func expectTree(c *harness.Ctx, root string, want image.Tree, what string, ignore ...string) {
	p := image.Compare(want, c.GuestTree(root), ignore...)
	c.Expect(len(p) == 0, "%s: the files differ: %s", what, report.Head(strings.Join(p, "; "), 1500))
}

// fsx runs the suite's fsx (random reads, writes, truncations, mapped and unbuffered I/O
// against a model file) on a volume; returns the model's path.
func fsx(c *harness.Ctx, v *harness.Volume, file string, seed uint64, ops int) string {
	model := c.Tool(fmt.Sprintf("%s_model_%s.bin", strings.ToLower(c.Test.ID), v.Spec.ID))
	out := c.PS(fmt.Sprintf(`& %s fsx %s %d %d 16777216 %s; "RC=$LASTEXITCODE"`, c.Tool("fsx.exe"), v.Path(file), seed, ops, model), time.Hour).Stdout
	c.Expect(strings.Contains(out, "RC=0"), "fsx on %s failed: %s\n%s", c.FS.Windows(), fsxVerdict(out), report.Tail(out, 3000))
	return model
}

// fsxOnNVMe: whether fsx can be expected to pass on an NVMe disk. Windows' exFAT shows stale
// data there where a file grew past its valid data (23 of 24 runs on a plain disk, without
// WinLUKS, in F19; none of 24 on a USB disk).
func fsxOnNVMe(c *harness.Ctx) bool { return c.FS.Name() != "exfat" }

// fsxVerdict returns the line where fsx says what went wrong, which comes before its
// operation history (and so is the first thing a tail of the output loses).
func fsxVerdict(out string) string {
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		for _, p := range []string{"MISMATCH", "FAIL", "SHORT READ", "UNBUFFERED READ"} {
			if strings.HasPrefix(l, p) {
				return l
			}
		}
	}
	return "(no verdict line)"
}

// explorerOn opens an Explorer window on the desktop showing letter:\folder (a new folder
// each time: Explorer only reactivates a window already showing the same path) and waits
// until Explorer holds handles on the drive.
func explorerOn(c *harness.Ctx, letter, folder string) int {
	c.PS(fmt.Sprintf(`New-Item -ItemType Directory %s:\%s -Force | Out-Null`, letter, folder), time.Minute)
	_, err := c.G.RunInteractive(fmt.Sprintf(`explorer.exe %s:\%s`, letter, folder), false, time.Minute)
	c.Must(err, "starting Explorer")
	held := 0
	for i := 0; i < 10 && held <= 0; i++ {
		time.Sleep(3 * time.Second)
		held = explorerHandles(c, letter)
	}
	c.Expect(held > 0, "Explorer holds no handle on %s: (the test would prove nothing)", letter)
	c.Logf("Explorer holds %d handle(s) on %s:", held, letter)
	return held
}

func explorerHandles(c *harness.Ctx, letter string) int {
	return guesttools.Handles(c.PS(fmt.Sprintf("& %s handles explorer.exe %s:", c.Tool("fsx.exe"), letter), 2*time.Minute).Stdout)
}

// ejector asks for the safe removal of a test disk (as the tray icon does).
func ejector(c *harness.Ctx, id string) string {
	return c.PS(c.Tool("ejector.exe")+" "+vm.SerialOf(id), 0).Stdout
}

// putFiles copies files (plain ASCII names) onto a mounted volume through the guest.
func putFiles(c *harness.Ctx, v *harness.Volume, files image.Files) {
	var paths []string
	for name, data := range files {
		p := c.Path("put_" + name)
		c.Must(os.WriteFile(p, data, 0o644), "writing %s", name)
		paths = append(paths, p)
	}
	c.Push(paths...)
	for name := range files {
		c.MustPS(fmt.Sprintf("Copy-Item %s %s", c.Tool("put_"+name), v.Path(name)), 5*time.Minute)
		os.Remove(c.Path("put_" + name))
	}
}
