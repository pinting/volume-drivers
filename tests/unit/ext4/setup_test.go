// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package ext4unit tests WinExt4's ext4 core on the host. The core is compiled for Linux with
// sanitizers (host/e4walk.c), and is used for reading and writing images created by e2fsprogs from
// a source tree, with lots of different mkfs options. Everything that it reads and writes has to
// match.
package ext4unit

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

var (
	walkerOnce sync.Once
	walkerPath string
	walkerErr  error
)

func getRepoRoot() string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

// buildWalker builds e4walk once per test run.
func buildWalker(t *testing.T) string {
	t.Helper()

	for _, tool := range []string{"gcc", "mkfs.ext4", "e2fsck", "debugfs"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("missing " + tool)
		}
	}

	walkerOnce.Do(func() {
		// Every run has its own folder, so that runs can't replace each other's program. TestMain
		// deletes it.
		var dir string
		dir, walkerErr = os.MkdirTemp("", "e4walk")

		if walkerErr == nil {
			walkerPath = filepath.Join(dir, "e4walk-asan")
			walkerErr = ext4img.BuildWalker(getRepoRoot(), walkerPath, "address,undefined")
		}
	})

	if walkerErr != nil {
		t.Fatal(walkerErr)
	}

	return walkerPath
}

// profileTests creates the images of different profiles for a test, which share their source trees.
type profileTests struct {
	walker string
	root   string
	mu     sync.Mutex
	trees  map[string]string // by Profile.SourceKey
}

func newProfileTests(t *testing.T) *profileTests {
	t.Helper()

	walker := buildWalker(t)
	dir, err := ext4img.CreateSourceRoot()

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { os.RemoveAll(dir) })

	return &profileTests{walker: walker, root: dir, trees: map[string]string{}}
}

// createSource creates the source tree for a profile if it doesn't exist yet.
func (pt *profileTests) createSource(t *testing.T, p ext4img.Profile) string {
	t.Helper()
	pt.mu.Lock()
	defer pt.mu.Unlock()

	dir, ok := pt.trees[p.SourceKey()]

	if !ok {
		dir = filepath.Join(pt.root, p.SourceKey())

		if err := ext4img.CreateSource(dir, p.Source); err != nil {
			t.Fatal(err)
		}

		pt.trees[p.SourceKey()] = dir
	}

	return dir
}

// createImage creates the image for a profile, and returns its contents as seen by the core.
func (pt *profileTests) createImage(t *testing.T, p ext4img.Profile, img string) ext4img.Tree {
	t.Helper()

	if err := ext4img.BuildImage(p, pt.createSource(t, p), img); err != nil {
		t.Fatal(err)
	}

	return walkImage(t, pt.walker, p.Sector, img)
}

// findProfiles returns the profiles with these names.
func findProfiles(t *testing.T, names []string) []ext4img.Profile {
	t.Helper()

	var profiles []ext4img.Profile

	for _, p := range ext4img.ListProfiles() {
		if slices.Contains(names, p.Name) {
			profiles = append(profiles, p)
		}
	}

	if len(profiles) != len(names) {
		t.Fatalf("%d of the %d profiles %v exist", len(profiles), len(names), names)
	}

	return profiles
}

// keepsWork returns whether to keep scripts and images for debugging. WRITE_TEST_KEEP is the
// directory for these.
func keepsWork() bool {
	return os.Getenv("WRITE_TEST_KEEP") != ""
}

// createWorkDir returns a new directory, which is temporary unless we're keeping the files.
func createWorkDir(t *testing.T, name string) string {
	t.Helper()

	if !keepsWork() {
		return t.TempDir()
	}

	work := filepath.Join(os.Getenv("WRITE_TEST_KEEP"), name)

	os.RemoveAll(work)

	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}

	return work
}

// getSeed adds WRITE_TEST_SEED to a test's own seed, for doing a different run.
func getSeed(own int) int64 {
	v, _ := strconv.ParseInt(os.Getenv("WRITE_TEST_SEED"), 10, 64)

	return int64(own) + v*7919
}

// getEnvInt returns the value of an environment variable if this is a positive number, or otherwise
// usual.
func getEnvInt(name string, usual int) int {
	value, err := strconv.Atoi(os.Getenv(name))

	if err != nil || value <= 0 {
		return usual
	}

	return value
}
