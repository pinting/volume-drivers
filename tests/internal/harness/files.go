// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/vm"
)

// HashFile returns the SHA-256 of a file in the guest in hex.
func (c *Ctx) HashFile(path string) string {
	h, err := c.Guest.HashFile(path)

	c.Must(err, "hashing %s", path)

	return h
}

// ReadText returns the contents of a text file in the guest, or "" if it doesn't exist.
func (c *Ctx) ReadText(path string) string {
	return c.Guest.ReadText(path)
}

// WaitText waits until a text file in the guest contains want, and returns its contents.
func (c *Ctx) WaitText(path, want string, timeout time.Duration) string {
	var text string
	ok := wait.Until(timeout, 100*time.Millisecond, func() bool {
		text = c.ReadText(path)

		return strings.Contains(text, want)
	})

	c.Expect(ok, "%s: no %q within %s:\n%s", path, want, timeout, report.Tail(text, 2000))

	return text
}

// WaitFile waits until a file exists in the guest.
func (c *Ctx) WaitFile(path string, timeout time.Duration) {
	ok := wait.Until(timeout, 200*time.Millisecond, func() bool {
		return strings.TrimSpace(c.RunPS("Test-Path -LiteralPath "+vm.Quote(path), time.Minute).Stdout) == "True"
	})

	c.Expect(ok, "%s doesn't exist after %s", path, timeout)
}

// Remove deletes a file in the guest if it exists.
func (c *Ctx) Remove(path string) {
	c.RunPS("Remove-Item -Force -LiteralPath "+vm.Quote(path)+" -ErrorAction SilentlyContinue", time.Minute)
}

// TreeGuest is the directory in the guest used by PushTree.
const TreeGuest = `C:\wltree`

// PushTree creates the test tree on the host, copies it to TreeGuest, and returns the expected
// hashes.
func (c *Ctx) PushTree() image.Tree {
	t, err := image.CreateTree(c.Path("tree"), c.Seed)

	c.Must(err, "making test tree")
	c.Must(c.Guest.PushTree(c.Path("tree"), TreeGuest), "pushing test tree")

	return t
}

// CopyTree copies TreeGuest to letter:\sub using robocopy.
func (c *Ctx) CopyTree(letter, sub string) {
	rc, out := c.Run(fmt.Sprintf(`robocopy %s %s:\%s /E /R:0 /W:0 /NFL /NDL /NJH /NP`, TreeGuest, letter, sub), 30*time.Minute)

	c.Expect(rc >= 0 && rc < 8, "robocopy to %s: failed (%d):\n%s", letter, rc, report.Tail(out, 2000))
}

// HashGuestTree returns the hashes of all files below root in the guest.
func (c *Ctx) HashGuestTree(root string) image.Tree {
	t, err := c.Guest.HashTree(root)

	c.Must(err, "hashing %s", root)

	return t
}
