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

// BuildImage creates the image for a profile from the source tree in src. img is a new file.
func BuildImage(p Profile, src, img string) error {
	if err := image.CreateSparse(img, int64(p.SizeMB)<<20); err != nil {
		return err
	}

	mkfs := slices.Concat([]string{"mkfs.ext4", "-F", "-q", "-L", "e4test"}, p.Mkfs, []string{"-d", src, img})

	if _, err := run(mkfs...); err != nil {
		return err
	}

	// ignore the exit code, as it only says that something was corrected; we run e2fsck again below
	if p.Fix {
		_ = exec.Command("e2fsck", "-fy", img).Run()
	}

	if p.Tune != nil {
		if _, err := run(slices.Concat([]string{"tune2fs"}, p.Tune, []string{img})...); err != nil {
			return err
		}
	}

	for _, command := range p.Debugfs {
		if _, err := run("debugfs", "-w", "-R", command, img); err != nil {
			return err
		}
	}

	if p.Rehash {
		_ = exec.Command("e2fsck", "-fyD", img).Run()
	}

	_, err := run("e2fsck", "-fn", img)

	return err
}

var blockSizeRE = regexp.MustCompile(`(?m)^Block size: *(\d+)$`)

// MakeJournalDirty uses debugfs to add a transaction to the journal that fills the data block of
// a.txt with "J". It leaves the journal in need of recovery (needs_recovery).
func MakeJournalDirty(img string) error {
	stat, err := run("debugfs", "-R", "stat /a.txt", img)

	if err != nil {
		return err
	}

	_, extent, ok := strings.Cut(stat, "(0):")

	if !ok {
		return fmt.Errorf("no extent in\n%s", stat)
	}

	size, err := readBlockSize(img)

	if err != nil {
		return err
	}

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

	super, err := run("dumpe2fs", "-h", img)

	if err != nil {
		return err
	}

	if !strings.Contains(super, "needs_recovery") {
		return errors.New("debugfs didn't leave a journal to recover")
	}

	return nil
}

func readBlockSize(img string) (int, error) {
	super, err := run("dumpe2fs", "-h", img)

	if err != nil {
		return 0, err
	}

	found := blockSizeRE.FindStringSubmatch(super)

	if found == nil {
		return 0, fmt.Errorf("no block size in\n%s", super)
	}

	return strconv.Atoi(found[1])
}

// BuildWalker builds e4walk to out, which is the driver's core compiled for the host
// (tests/unit/ext4/host). sanitize is the value for -fsanitize=, or "".
func BuildWalker(repo, out, sanitize string) error {
	core := filepath.Join(repo, "ext4", "src", "core")
	host := filepath.Join(repo, "tests", "unit", "ext4", "host")
	args := []string{
		"gcc", "-O1", "-g", "-Wall", "-Wextra", "-Wno-unused-parameter", "-Wno-sign-compare", "-Werror", "-Wno-error=tsan",
		"-I" + core, "-I" + host, "-o", out,
	}

	if sanitize != "" {
		args = append(args, "-fsanitize="+sanitize, "-fno-sanitize-recover=undefined", "-fno-omit-frame-pointer")
	}

	for _, dir := range []string{host, core} {
		sources, err := filepath.Glob(filepath.Join(dir, "*.c"))

		if err != nil {
			return err
		}

		args = append(args, sources...)
	}

	if _, err := run(append(args, "-lpthread")...); err != nil {
		return fmt.Errorf("failed to build e4walk: %w", err)
	}

	return nil
}

// run runs a program on the host and returns its output, or an error if it fails.
func run(argv ...string) (string, error) {
	r, err := hostexec.Must(nil, argv...)

	return r.Output(), err
}
