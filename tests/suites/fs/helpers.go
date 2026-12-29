// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package fs holds the tests of the file system layer: a file system (the one selected
// with --fs) on a volume of the stack under test (--enc: on WinLUKS, or on a plain disk
// as the baseline). They use harness.Volume only, so the same test runs on either stack
// and on any file system; tests of WinLUKS' own behaviour with a mounted file system
// (close, removal, sleep) are marked as having no plain variant.
package fs

import (
	"cmp"
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/targets/fs"
)

const (
	MiB        = 1 << 20
	GiB        = 1 << 30
	TiB        = 1 << 40
	passphrase = harness.Passphrase
)

func hasJournal(c fs.Caps) bool {
	return c.Journaled
}

func hasACLs(c fs.Caps) bool {
	return c.ACLs
}

func hasPagingFiles(c fs.Caps) bool {
	return c.PagingFiles
}

// filterHostFiles is files for a host-made file system, or nil when the host tools can't add any.
func filterHostFiles(c *harness.Ctx, f image.Files) image.Files {
	if !c.FS.Caps().HostFiles {
		return nil
	}

	return f
}

// generateFiles is n files of assorted sizes (and a unicode name) from the run's seed.
func generateFiles(c *harness.Ctx, stream uint64, sizes ...int) image.Files {
	f := image.Files{}

	for i, s := range sizes {
		f[fmt.Sprintf("f%02d_%d.bin", i, s)] = pattern.Bytes(c.Seed, stream+uint64(i), s)
	}

	f["ünicöde_日本.txt"] = []byte("Linux → Windows\r\n")

	return f
}

// checkFiles checks files on the volume against their contents.
func checkFiles(c *harness.Ctx, v *harness.Volume, files image.Files, what string) {
	for name, h := range files.Hash() {
		c.Expect(c.HashFile(v.Path(name)) == h, "%s: %s reads back wrong", what, name)
	}
}

// checkTree compares a guest directory with a tree.
func checkTree(c *harness.Ctx, root string, want image.Tree, what string, ignore ...string) {
	p := image.CompareTrees(want, c.HashGuestTree(root), ignore...)

	c.Expect(len(p) == 0, "%s: the files differ: %s", what, report.Head(strings.Join(p, "; "), 1500))
}

// RunFsx runs the suite's fsx (random reads, writes, truncations, mapped and unbuffered I/O
// against a model file) on a file of up to size bytes; returns the model's path.
func RunFsx(c *harness.Ctx, path string, seed uint64, ops, size int) string {
	model := c.Tool(fmt.Sprintf("%s_model_%s", strings.ToLower(c.Test.ID), strings.NewReplacer(":", "", `\`, "_").Replace(path)))
	rc, out := c.Run(fmt.Sprintf(`& %s %s %d %d %d %s`, getFsxCommand(c), path, seed, ops, size, model), time.Hour)

	c.Expect(rc == 0,
		"fsx on %s (%s, up to %d bytes) failed: %s\n%s", c.FS.Windows(), path, size, FindVerdict(out), report.Tail(out, 3000))

	return model
}

// getFsxCommand returns the command that runs fsx on the test's file system: NTFS, not ours, needs one that flushes its
// mapped writes (tests/guest/fsx/random.c).
func getFsxCommand(c *harness.Ctx) string {
	if c.FS.Name() == "ntfs" {
		return c.Tool("fsx.exe") + " fsx-flushed"
	}

	return c.Tool("fsx.exe") + " " + cmp.Or(os.Getenv("FSX_CMD"), "fsx")
}

// RunSmallFsx runs fsx on files of a few KiB in a folder: how those are stored (in the metadata, compressed,
// in a block of their own) changes with every other operation.
func RunSmallFsx(c *harness.Ctx, folder string) map[string]string {
	models := map[string]string{}

	for i, size := range []int{8 << 10, 12 << 10, 40 << 10} {
		file := fmt.Sprintf("small%d.bin", i)
		models[file] = RunFsx(c, strings.TrimSuffix(folder, `\`)+`\`+file, c.Seed+uint64(i), 25000, size)
	}

	return models
}

// canUseNVMe: whether fsx can be expected to pass on an NVMe disk. Windows' exFAT shows stale
// data there where a file grew past its valid data (23 of 24 runs on a plain disk, without
// WinLUKS, in F19; none of 24 on a USB disk).
func canUseNVMe(c *harness.Ctx) bool {
	return c.FS.Name() != "exfat"
}

// FindVerdict returns the line where fsx says what went wrong, which comes before its
// operation history (and so is the first thing a tail of the output loses).
func FindVerdict(out string) string {
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)

		for _, p := range []string{"MISMATCH", "SIZE MISMATCH", "FAIL", "SHORT"} {
			if strings.HasPrefix(l, p) {
				return l
			}
		}
	}

	return "(no verdict line)"
}

// openExplorer opens an Explorer window on the desktop showing letter:\folder (a new folder
// each time: Explorer only reactivates a window already showing the same path) and waits
// until Explorer holds handles on the drive and is done with opening the window: while it still
// looks at files, a safe removal is refused, rightly.
func openExplorer(c *harness.Ctx, letter, folder string) int {
	c.RunPS(fmt.Sprintf(`New-Item -ItemType Directory %s:\%s -Force | Out-Null`, letter, folder), time.Minute)

	_, err := c.Guest.RunInteractive(fmt.Sprintf(`explorer.exe %s:\%s`, letter, folder), false, time.Minute)

	c.Must(err, "starting Explorer")

	held, same := 0, 0

	wait.Until(time.Minute, 500*time.Millisecond, func() bool {
		n := countExplorerHandles(c, letter)

		if n != held {
			held, same = n, 0
		}

		same++

		return held > 0 && same > 4
	})

	if held == 0 {
		c.Fatalf("Explorer holds no handle on %s: (the test would prove nothing)\n%s", letter, describeExplorer(c, letter))
	}

	c.Logf("Explorer holds %d handle(s) on %s:", held, letter)

	return held
}

// describeExplorer tells an Explorer that hasn't opened its window from one that waits for the drive.
func describeExplorer(c *harness.Ctx, letter string) string {
	screen := c.VM.Diagnose("explorer")
	out := c.RunPS(fmt.Sprintf(`$t = [Diagnostics.Stopwatch]::StartNew()
Get-ChildItem -Force %s:\ | Out-Null
"a listing of the drive takes $($t.ElapsedMilliseconds) ms"
Get-Process explorer, dllhost, MsMpEng, SearchIndexer -ErrorAction SilentlyContinue |
    Format-Table Id, ProcessName, StartTime, CPU, Responding, MainWindowTitle -AutoSize | Out-String -Width 200
Get-Process explorer | ForEach-Object { $_.Threads } | Group-Object ThreadState, WaitReason -NoElement | Out-String
Get-WinEvent -FilterHashtable @{LogName='Application'; Level=1,2; StartTime=(Get-Date).AddMinutes(-5)} -ErrorAction SilentlyContinue |
    Select-Object -First 5 | ForEach-Object { $_.Message }`, letter), 2*time.Minute).Stdout

	time.Sleep(time.Minute)

	return fmt.Sprintf("%s\n%s\na minute later it holds %d", screen, out, countExplorerHandles(c, letter))
}

func countExplorerHandles(c *harness.Ctx, letter string) int {
	return guesttools.ParseHandles(c.RunPS(fmt.Sprintf("& %s handles explorer.exe %s:", c.Tool("fsx.exe"), letter), 2*time.Minute).Stdout)
}

// copyFiles copies files (plain ASCII names) onto a mounted volume through the guest.
func copyFiles(c *harness.Ctx, v *harness.Volume, files image.Files) {
	var paths []string

	for name, data := range files {
		p := c.Path("put_" + name)

		c.Must(os.WriteFile(p, data, 0o644), "writing %s", name)

		paths = append(paths, p)
	}

	c.Push(paths...)

	for name := range files {
		c.MustRunPS(fmt.Sprintf("Copy-Item %s %s", c.Tool("put_"+name), v.Path(name)), 5*time.Minute)
		os.Remove(c.Path("put_" + name))
	}
}
