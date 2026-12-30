// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"path/filepath"
	"strings"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

// stressProfile is a volume for TestStress.
type stressProfile struct {
	name    string
	size    string
	options []string
	// shut down while deleted files are still open, which get freed so that nothing is left for the
	// next mount
	shutdown bool
}

var stressProfiles = []stressProfile{
	{name: "default", size: "64M"},
	{name: "1k", size: "64M", options: []string{"-b", "1024"}},
	{name: "full", size: "12M", options: []string{"-b", "1024", "-J", "size=1"}},
	{name: "orphan-file", size: "64M", options: []string{"-O", "orphan_file"}},
	{name: "orphan-list", size: "64M", options: []string{"-O", "^orphan_file"}},
	{name: "bigalloc", size: "64M", options: []string{"-O", "bigalloc", "-C", "16384"}},
	{name: "inline-ea", size: "64M", options: []string{"-O", "inline_data,ea_inode"}},
	{name: "quota", size: "64M", options: []string{"-O", "quota", "-b", "1024"}},
	{name: "casefold", size: "64M", options: []string{"-O", "casefold", "-E", "encoding=utf8"}},
	{name: "no-journal", size: "64M", options: []string{"-O", "^has_journal"}},
	{name: "ext3", size: "64M", options: []string{"-t", "ext3"}},
	{name: "shutdown", size: "64M", shutdown: true},
	{name: "shutdown-list", size: "64M", options: []string{"-O", "^orphan_file"}, shutdown: true},
}

// TestStress uses the core from several threads (host/stress.c), with both ASan and TSan. After
// this e2fsck mustn't find any errors on the volume.
func TestStress(t *testing.T) {
	asan := buildWalker(t)
	tsan := filepath.Join(filepath.Dir(asan), "e4walk-tsan")

	if err := ext4img.BuildWalker(getRepoRoot(), tsan, "thread"); err != nil {
		t.Fatal(err)
	}

	for _, p := range stressProfiles {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			p.stress(t, asan)
			p.stress(t, tsan)
		})
	}
}

func (p stressProfile) stress(t *testing.T, walker string) {
	t.Helper()

	img := createImage(t, p.size, p.options...)
	args := []string{"-w", img, "stress", "6", "4", "1"}

	if p.shutdown {
		args = append(args, "shutdown")
	}

	suppressions := filepath.Join(getRepoRoot(), "tests", "unit", "ext4", "host", "tsan.supp")
	env := []string{"TSAN_OPTIONS=history_size=4 suppressions=" + suppressions}
	stdout, stderr, code := runWalker(walker, env, args...)

	// TSan needs the kernel to put the libraries at certain addresses. In a container it can't ask
	// for this, and only some of the attempts are lucky. It gives up before touching the image.
	for try := 0; try < 500 && strings.Contains(stderr, "incompatible memory layout"); try++ {
		stdout, stderr, code = runWalker(walker, env, args...)
	}

	if code != 0 {
		t.Fatalf("%s: exit %d\n%s", filepath.Base(walker), code, getTail(stdout+stderr))
	}

	checkImage(t, img, "the stress of "+filepath.Base(walker))
}
