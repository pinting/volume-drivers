// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4img

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
)

// run runs a host program that must succeed; returns what it printed.
func run(argv ...string) (string, error) {
	r, err := hostexec.Must(nil, argv...)

	return r.Output(), err
}

// Build makes the profile's image (img, a new file) from the source tree src.
func Build(p Profile, src, img string) error {
	os.Remove(img)

	if err := image.CreateSparse(img, int64(p.SizeMB)<<20); err != nil {
		return err
	}

	if _, err := run(slices.Concat([]string{"mkfs.ext4", "-F", "-q", "-L", "e4test"}, p.Mkfs, []string{"-d", src, img})...); err != nil {
		return err
	}

	// (e2fsck's exit code says that it corrected something; the last one tells whether all is well)
	if p.Fix {
		exec.Command("e2fsck", "-fy", img).Run()
	}

	if p.Tune != nil {
		if _, err := run(slices.Concat([]string{"tune2fs"}, p.Tune, []string{img})...); err != nil {
			return err
		}
	}

	for _, c := range p.Debugfs {
		if _, err := run("debugfs", "-w", "-R", c, img); err != nil {
			return err
		}
	}

	if p.Rehash {
		exec.Command("e2fsck", "-fyD", img).Run()
	}

	_, err := run("e2fsck", "-fn", img)

	return err
}

var blockSizeRE = regexp.MustCompile(`(?m)^Block size: *(\d+)$`)

// DirtyJournal logs a transaction with debugfs that replaces a.txt's data block with
// "J"s, leaving the journal to be recovered (needs_recovery).
func DirtyJournal(img string) error {
	stat, err := run("debugfs", "-R", "stat /a.txt", img)

	if err != nil {
		return err
	}

	_, extent, ok := strings.Cut(stat, "(0):")

	if !ok {
		return fmt.Errorf("no extent in\n%s", stat)
	}

	super, err := run("dumpe2fs", "-h", img)

	if err != nil {
		return err
	}

	m := blockSizeRE.FindStringSubmatch(super)

	if m == nil {
		return fmt.Errorf("no block size in\n%s", super)
	}

	size, _ := strconv.Atoi(m[1])
	block := img + ".blk"

	defer os.Remove(block)

	if err := os.WriteFile(block, bytes.Repeat([]byte("J"), size), 0o644); err != nil {
		return err
	}

	if _, err := run("debugfs", "-w", "-R", "jo", img); err != nil {
		return err
	}

	script := fmt.Sprintf("jo\njw -b %s %s\njc\n", strings.Fields(extent)[0], block)

	if _, err := hostexec.Must([]byte(script), "debugfs", "-w", "-f", "-", img); err != nil {
		return err
	}

	if super, err = run("dumpe2fs", "-h", img); err != nil {
		return err
	}

	if !strings.Contains(super, "needs_recovery") {
		return errors.New("debugfs didn't leave a journal to recover")
	}

	return nil
}

// BuildWalker builds e4walk (the core for the host, tests/unit/ext4/host) into out;
// sanitize (may be empty) is what -fsanitize= takes.
func BuildWalker(repo, out, sanitize string) error {
	core := filepath.Join(repo, "ext4", "src", "core")
	host := filepath.Join(repo, "tests", "unit", "ext4", "host")
	args := []string{"-O1", "-g", "-Wall", "-Wextra", "-Wno-unused-parameter", "-Wno-sign-compare", "-Werror", "-Wno-error=tsan",
		"-I" + core, "-I" + host, "-o", out}

	if sanitize != "" {
		args = append(args, "-fsanitize="+sanitize, "-fno-sanitize-recover=undefined", "-fno-omit-frame-pointer")
	}

	srcs, _ := filepath.Glob(filepath.Join(core, "*.c"))
	hsrcs, _ := filepath.Glob(filepath.Join(host, "*.c"))
	args = append(args, hsrcs...)
	args = append(args, srcs...)
	args = append(args, "-lpthread")

	if _, err := run(append([]string{"gcc"}, args...)...); err != nil {
		return fmt.Errorf("building e4walk: %w", err)
	}

	return nil
}
