// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"os"
	"path/filepath"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

// partition is a filesystem in its own image file, to be copied to a disk.
type partition struct {
	name  string
	image string
	size  int64
}

// makePartition creates a filesystem using mkfs.ext4. If source isn't "" it contains the files from
// this directory.
func makePartition(c *harness.Ctx, name, source string, sizeMB int, options ...string) partition {
	img := c.Path("e4_" + name + ".img")
	size := int64(sizeMB) << 20

	os.Remove(img)
	c.Must(image.CreateSparse(img, size), "creating sparse image %s", img)

	args := append([]string{"mkfs.ext4", "-F", "-q", "-L", name}, options...)

	if source != "" {
		args = append(args, "-d", source)
	}

	_, err := hostexec.Must(nil, append(args, img)...)

	c.Must(err, "making %s", name)

	return partition{name: name, image: img, size: size}
}

// buildProfile creates the filesystem for a profile (ext4img.ListProfiles).
func buildProfile(c *harness.Ctx, profile ext4img.Profile) partition {
	source := prepareSource(c, profile.Source, profile.SourceKey())
	img := c.Path("e4_" + profile.Name + ".img")

	c.Must(ext4img.BuildImage(profile, source, img), "building profile image %s", profile.Name)

	return partition{name: profile.Name, image: img, size: int64(profile.SizeMB) << 20}
}

// prepareSource returns a directory with files for creating filesystems. It's only created once.
func prepareSource(c *harness.Ctx, opts ext4img.Opts, key string) string {
	return c.Cache("e4src-"+key, func() any {
		dir := c.SharedRAMPath("e4src-" + key)

		os.RemoveAll(dir)
		c.Must(ext4img.CreateSource(dir, opts), "making ext4 source tree %s", key)

		return dir
	}).(string)
}

// findWalker returns the path of e4walk, which is the driver's filesystem code as a program for the
// host. It's only built once.
func findWalker(c *harness.Ctx) string {
	return c.Cache("e4walk", func() any {
		path := filepath.Join(c.Root, "build", "e4walk")

		c.Must(os.MkdirAll(filepath.Dir(path), 0o755), "creating build dir for e4walk")
		c.Must(ext4img.BuildWalker(c.Root, path, ""), "building e4walk")

		return path
	}).(string)
}

// changeWithWalker modifies a filesystem using a script for e4walk.
func changeWithWalker(c *harness.Ctx, img, name string, commands ...string) {
	path := c.Path(name + ".e4script")

	c.Must(os.WriteFile(path, []byte(strings.Join(commands, "\n")+"\n"), 0o644), "writing e4walk script %s", name)

	defer os.Remove(path)

	_, err := hostexec.Must(nil, findWalker(c), "-w", img, "run", path)

	c.Must(err, "e4walk script %s", name)
}

func changeWithDebugfs(c *harness.Ctx, img string, commands ...string) {
	for _, command := range commands {
		_, err := hostexec.Must(nil, "debugfs", "-w", "-R", command, img)

		c.Must(err, "changing %s", img)
	}
}

// checkClean checks a filesystem on the host using e2fsck -fn, which doesn't change anything.
func checkClean(c *harness.Ctx, img, what string) {
	ok, out, err := (ext4fs.Ext4{}).Check(img)

	c.Must(err, "%s: e2fsck", what)
	c.Expect(ok, "%s: e2fsck found problems:\n%s", what, report.Tail(out, 3000))
}

// repair runs e2fsck with options that modify the filesystem, i.e. -fy after taking shortcuts with
// debugfs, or -p for replaying the journal.
func repair(c *harness.Ctx, img, options string) {
	result, err := hostexec.Run(nil, 0, "e2fsck", options, img)

	c.Must(err, "e2fsck %s", options)
	c.Expect(result.Code&^3 == 0, // 1 and 2 mean that errors were corrected
		"e2fsck %s %s: exit code %d:\n%s", options, img, result.Code, report.Tail(result.Output(), 3000))
}

func hashImage(c *harness.Ctx, path string) string {
	hash, err := image.HashFile(path)

	c.Must(err, "hashing %s", path)

	return hash
}

func checkUnchanged(c *harness.Ctx, path, hash, what string) {
	c.Expect(hashImage(c, path) == hash, "%s: read-only disk image was modified", what)
}
