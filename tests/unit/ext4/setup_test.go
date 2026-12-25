// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package ext4unit tests WinExt4's ext4 core on the host: the core is built for Linux
// with the sanitizers (host/e4walk.c) and reads/writes images e2fsprogs made from a source
// tree, over a matrix of mkfs options; everything it reads and writes must match.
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

// buildWalker builds the walker once per test run.
func buildWalker(t *testing.T) string {
	t.Helper()

	for _, tool := range []string{"gcc", "mkfs.ext4", "e2fsck", "debugfs"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("missing " + tool)
		}
	}

	walkerOnce.Do(func() {
		dir := filepath.Join(getRepoRoot(), "build", "host_tests")
		walkerPath = filepath.Join(dir, "e4walk-asan")
		walkerErr = os.MkdirAll(dir, 0o755)

		if walkerErr == nil {
			walkerErr = ext4img.BuildWalker(getRepoRoot(), walkerPath, "address,undefined")
		}
	})

	if walkerErr != nil {
		t.Fatal(walkerErr)
	}

	return walkerPath
}

// profileTests makes images of profiles for a test, whose source trees they share.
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

// createSource makes (once) the createSource tree of a profile.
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

// createImage makes the profile's createImage, img, and returns what the core sees in it.
func (pt *profileTests) createImage(t *testing.T, p ext4img.Profile, img string) ext4img.Tree {
	t.Helper()

	if err := ext4img.BuildImage(p, pt.createSource(t, p), img); err != nil {
		t.Fatal(err)
	}

	return walkImage(t, pt.walker, p.Sector, img)
}

// findProfiles returns the profiles of these names.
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

// keepsWork says whether scripts and images are to be left for a look (WRITE_TEST_KEEP is the directory for them).
func keepsWork() bool {
	return os.Getenv("WRITE_TEST_KEEP") != ""
}

// createWorkDir is a temporary directory, or one that stays.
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

// getSeed moves a test's own seed by WRITE_TEST_SEED, for other runs than the usual one.
func getSeed(own int) int64 {
	v, _ := strconv.ParseInt(os.Getenv("WRITE_TEST_SEED"), 10, 64)

	return int64(own) + v*7919
}

// getEnvInt is a positive number from the environment, or usual.
func getEnvInt(name string, usual int) int {
	value, err := strconv.Atoi(os.Getenv(name))

	if err != nil || value <= 0 {
		return usual
	}

	return value
}
