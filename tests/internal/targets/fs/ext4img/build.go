// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4img

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func run(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		s := string(out)
		if len(s) > 3000 {
			s = "..." + s[len(s)-3000:]
		}
		return s, fmt.Errorf("%s %s: %v\n%s", name, strings.Join(args, " "), err, s)
	}
	return string(out), nil
}

// Build makes the profile's image (img, a new file) from the source tree src.
func Build(p Profile, src, img string) error {
	os.Remove(img)
	f, err := os.Create(img)
	if err != nil {
		return err
	}
	f.Truncate(int64(p.SizeMB) << 20)
	f.Close()
	args := append([]string{"-F", "-q", "-L", "e4test"}, p.Mkfs...)
	args = append(args, "-d", src, img)
	if _, err := run("mkfs.ext4", args...); err != nil {
		return err
	}
	if p.Fix {
		exec.Command("e2fsck", "-fy", img).Run()
	}
	if p.Tune != nil {
		if _, err := run("tune2fs", append(p.Tune, img)...); err != nil {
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
	_, err = run("e2fsck", "-fn", img)
	return err
}

// DirtyJournal logs a transaction with debugfs that replaces a.txt's data block with
// "J"s, leaving the journal to be recovered (needs_recovery).
func DirtyJournal(img string) error {
	stat, err := run("debugfs", "-R", "stat /a.txt", img)
	if err != nil {
		return err
	}
	i := strings.Index(stat, "(0):")
	if i < 0 {
		return fmt.Errorf("no extent in\n%s", stat)
	}
	blk := strings.Fields(stat[i+4:])[0]
	bs, err := run("sh", "-c", "dumpe2fs -h "+img+" 2>/dev/null | sed -n 's/^Block size: *//p'")
	if err != nil {
		return err
	}
	n, _ := strconv.Atoi(strings.TrimSpace(bs))
	dataFile := img + ".blk"
	defer os.Remove(dataFile)
	if err := os.WriteFile(dataFile, []byte(strings.Repeat("J", n)), 0o644); err != nil {
		return err
	}
	if _, err := run("debugfs", "-w", "-R", "jo", img); err != nil {
		return err
	}
	if _, err := run("sh", "-c", fmt.Sprintf("printf 'jo\\njw -b %s %s\\njc\\n' | debugfs -w -f - %s", blk, dataFile, img)); err != nil {
		return err
	}
	out, err := run("dumpe2fs", "-h", img)
	if err != nil {
		return err
	}
	if !strings.Contains(out, "needs_recovery") {
		return fmt.Errorf("debugfs didn't leave a journal to recover")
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
	if o, err := exec.Command("gcc", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("building e4walk: %v\n%s", err, o)
	}
	return nil
}
