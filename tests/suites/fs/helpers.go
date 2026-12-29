// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package fs contains the tests for filesystems. They run on a volume with the filesystem selected
// using --fs and the encryption layer selected using --enc, i.e. on WinLUKS or on a plain disk for
// comparison. They only use harness.Volume, so that they work with all combinations. Tests for how
// WinLUKS behaves with a mounted filesystem (closing, removal, sleep) are marked as needing
// encryption.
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

// filterHostFiles returns the files to add when creating the filesystem on the host, or nil if the
// host's tools can't do this.
func filterHostFiles(c *harness.Ctx, f image.Files) image.Files {
	if !c.FS.Caps().HostFiles {
		return nil
	}

	return f
}

// generateFiles returns files of these sizes with random contents based on the seed, one of which
// has a Unicode name.
func generateFiles(c *harness.Ctx, stream uint64, sizes ...int) image.Files {
	f := image.Files{}

	for i, s := range sizes {
		f[fmt.Sprintf("f%02d_%d.bin", i, s)] = pattern.Bytes(c.Seed, stream+uint64(i), s)
	}

	f["ünicöde_日本.txt"] = []byte("Linux → Windows\r\n")

	return f
}

// checkFiles checks the contents of files on the volume.
func checkFiles(c *harness.Ctx, v *harness.Volume, files image.Files, what string) {
	for name, h := range files.Hash() {
		c.Expect(c.HashFile(v.Path(name)) == h, "%s: %s reads back wrong", what, name)
	}
}

// checkTree compares a directory in the guest with a tree.
func checkTree(c *harness.Ctx, root string, want image.Tree, what string, ignore ...string) {
	p := image.CompareTrees(want, c.HashGuestTree(root), ignore...)

	c.Expect(len(p) == 0, "%s: the files differ: %s", what, report.Head(strings.Join(p, "; "), 1500))
}

// RunFsx runs our fsx on a file of up to size bytes. It does random reads, writes, truncations, and
// mapped and unbuffered I/O, and compares the results with a model. RunFsx returns the path of the
// model file.
func RunFsx(c *harness.Ctx, path string, seed uint64, ops, size int) string {
	model := c.Tool(fmt.Sprintf("%s_model_%s", strings.ToLower(c.Test.ID), strings.NewReplacer(":", "", `\`, "_").Replace(path)))
	rc, out := c.Run(fmt.Sprintf(`& %s %s %d %d %d %s`, getFsxCommand(c), path, seed, ops, size, model), time.Hour)

	c.Expect(rc == 0,
		"fsx on %s (%s, up to %d bytes) failed: %s\n%s", c.FS.Windows(), path, size, FindVerdict(out), report.Tail(out, 3000))

	return model
}

// getFsxCommand returns the command for running fsx on the test's filesystem. On NTFS, unlike on
// our own, fsx has to flush its mapped writes (tests/guest/fsx/random.c).
func getFsxCommand(c *harness.Ctx) string {
	if c.FS.Name() == "ntfs" {
		return c.Tool("fsx.exe") + " fsx-flushed"
	}

	return c.Tool("fsx.exe") + " " + cmp.Or(os.Getenv("FSX_CMD"), "fsx")
}

// RunSmallFsx runs fsx on files of a few KiB in a directory. How these are stored (inline in the
// metadata, compressed, in their own block) changes with every other operation.
func RunSmallFsx(c *harness.Ctx, folder string) map[string]string {
	models := map[string]string{}

	for i, size := range []int{8 << 10, 12 << 10, 40 << 10} {
		file := fmt.Sprintf("small%d.bin", i)
		models[file] = RunFsx(c, strings.TrimSuffix(folder, `\`)+`\`+file, c.Seed+uint64(i), 25000, size)
	}

	return models
}

// canUseNVMe returns whether fsx should pass on an NVMe disk. Windows' exFAT returns stale data on
// these if a file was extended beyond its valid data length. This happened in 23 out of 24 runs on
// a plain disk without WinLUKS in F19, but never in 24 runs on a USB disk.
func canUseNVMe(c *harness.Ctx) bool {
	return c.FS.Name() != "exfat"
}

// FindVerdict returns the line in which fsx says what went wrong. As it's before the history of
// operations, it's lost if only the end of the output gets logged.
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

// openExplorer opens an Explorer window for letter:\folder on the desktop. This has to be a new
// directory each time, as Explorer otherwise just activates the window that's already showing it.
// It then waits until Explorer has handles for the drive and has finished opening the window, as
// while it's still looking at files it's right for a safe removal to be refused.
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

// describeExplorer returns whether Explorer hasn't opened its window or is waiting for the drive.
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

// copyFiles copies files to a mounted volume using the guest. Their names have to be ASCII.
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
