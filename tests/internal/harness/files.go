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

// HashFile computes the HashFile-256 hex digest of a file inside the guest.
func (c *Ctx) HashFile(path string) string {
	h, err := c.Guest.HashFile(path)

	c.Must(err, "hashing %s", path)

	return h
}

// ReadText reads a text file from the guest (empty string if missing).
func (c *Ctx) ReadText(path string) string {
	return c.Guest.ReadText(path)
}

// WaitText waits until a guest text file contains want, and returns what is in it.
func (c *Ctx) WaitText(path, want string, timeout time.Duration) string {
	var text string
	ok := wait.Until(timeout, 100*time.Millisecond, func() bool {
		text = c.ReadText(path)

		return strings.Contains(text, want)
	})

	c.Expect(ok, "%s: no %q within %s:\n%s", path, want, timeout, report.Tail(text, 2000))

	return text
}

// Remove deletes a file in the guest, if it's there.
func (c *Ctx) Remove(path string) {
	c.RunPS("Remove-Item -Force -LiteralPath "+vm.Quote(path)+" -ErrorAction SilentlyContinue", time.Minute)
}

// TreeGuest is the guest staging directory for PushTree.
const TreeGuest = `C:\wltree`

// PushTree generates the deterministic test tree on the host, pushes it to TreeGuest,
// and returns its expected SHA-256 manifest.
func (c *Ctx) PushTree() image.Tree {
	t, err := image.CreateTree(c.Path("tree"), c.Seed)

	c.Must(err, "making test tree")
	c.Must(c.Guest.PushTree(c.Path("tree"), TreeGuest), "pushing test tree")

	return t
}

// CopyTree copies TreeGuest into letter:\sub using robocopy.
func (c *Ctx) CopyTree(letter, sub string) {
	rc, out := c.Run(fmt.Sprintf(`robocopy %s %s:\%s /E /R:0 /W:0 /NFL /NDL /NJH /NP`, TreeGuest, letter, sub), 30*time.Minute)

	c.Expect(rc >= 0 && rc < 8, "robocopy to %s: failed (%d):\n%s", letter, rc, report.Tail(out, 2000))
}

// HashGuestTree hashes all files under root in the guest.
func (c *Ctx) HashGuestTree(root string) image.Tree {
	t, err := c.Guest.HashTree(root)

	c.Must(err, "hashing %s", root)

	return t
}
