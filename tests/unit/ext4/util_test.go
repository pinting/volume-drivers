// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()

	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()

	b, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	return b
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	runCommand(t, "cp", "--sparse=always", src, dst)
}

// requireMemory skips a test that writes tens of gigabytes to images, unless these are in memory
// (the host's or the graphics card's) rather than on an SSD.
func requireMemory(t *testing.T) {
	t.Helper()

	if ok, what := image.IsInMemory(os.TempDir()); !ok && os.Getenv("CRASH_TEST_ON_DISK") == "" {
		t.Skipf("%s is on a disk (%s): point TMPDIR at a tmpfs (or set CRASH_TEST_ON_DISK=1)", os.TempDir(), what)
	}
}

func runCommand(t *testing.T, name string, args ...string) string {
	t.Helper()

	out, err := exec.Command(name, args...).CombinedOutput()

	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, getTail(string(out)))
	}

	return string(out)
}

func getTail(s string) string {
	if len(s) > 4000 {
		return "..." + s[len(s)-4000:]
	}

	return s
}

func crcOf(b []byte) string {
	return ext4img.ComputeCRC(b)
}

// runWalker runs e4walk, and returns its output, its errors and the exit code.
func runWalker(walker string, env []string, args ...string) (string, string, int) {
	var stdout, stderr strings.Builder

	cmd := exec.Command(walker, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()

	if err != nil && cmd.ProcessState == nil {
		return "", err.Error(), -1
	}

	return stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()
}

// writeScript writes the entries of a script to a file and returns the path.
func writeScript(t *testing.T, path string, entries ...string) string {
	t.Helper()
	writeFile(t, path, []byte(strings.Join(entries, "\n")+"\n"))

	return path
}

// runEntries runs a script on an image using the core. Nothing in it is allowed to fail.
func runEntries(t *testing.T, walker, img string, entries ...string) string {
	t.Helper()

	return runScript(t, walker, img, strings.Join(entries, "\n")+"\n")
}

// listFillEntries returns entries that allocate the whole volume to a file, using smaller and
// smaller pieces.
func listFillEntries(largest, smallest int) []string {
	var entries []string

	at := 0

	for size := largest; size >= smallest; size /= 2 {
		for range 3 {
			entries = append(entries, fmt.Sprintf("try falloc fill %d %d 0", at, size))
			at += largest
		}
	}

	return entries
}

// createImage creates a volume using mkfs.ext4.
func createImage(t *testing.T, size string, options ...string) string {
	t.Helper()

	img := filepath.Join(t.TempDir(), "fs.img")

	runCommand(t, "mkfs.ext4", append(append([]string{"-q", "-F"}, options...), img, size)...)

	return img
}

// showInode returns debugfs's description of a file.
func showInode(t *testing.T, img, path string) string {
	t.Helper()

	return runCommand(t, "debugfs", "-R", "stat "+path, img)
}

// writeAt changes several bytes in an image.
func writeAt(t *testing.T, img string, offset int64, data []byte) {
	t.Helper()

	if err := image.WriteAt(img, offset, data); err != nil {
		t.Fatal(err)
	}
}

func checkImage(t *testing.T, img, when string) {
	t.Helper()

	out, err := exec.Command("e2fsck", "-fn", img).CombinedOutput()

	if err != nil {
		t.Fatalf("e2fsck -fn after %s: %v\n%s", when, err, getTail(string(out)))
	}
}

func runScript(t *testing.T, walker, img, script string) string {
	t.Helper()

	f := img + ".script"

	if err := os.WriteFile(f, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := runWalker(walker, nil, "-w", img, "run", f)

	if code != 0 {
		t.Fatalf("script: exit %d\n%s", code, getTail(stderr))
	}

	return stdout + stderr
}
