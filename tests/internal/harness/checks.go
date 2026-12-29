// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/targets/enc"
)

var chkdskCodeRE = regexp.MustCompile(`CHKDSK_RC=(\d+)`)

// Format formats a volume with the current filesystem.
func (c *Ctx) Format(letter, label string) {
	c.Must(enc.FormatVolume(c.Guest, letter, c.FS, label), "formatting %s:", letter)
}

// Chkdsk runs chkdsk on a volume without fixing any errors. There's no chkdsk for our own drivers'
// filesystems.
func (c *Ctx) Chkdsk(letter string) (bool, string) {
	if c.FS != nil && c.FS.Caps().HostOnly {
		return true, "chkdsk does not support " + c.FS.Windows()
	}

	out := c.RunPS(fmt.Sprintf(`chkdsk %s: 2>&1 | Out-String -Width 200; "CHKDSK_RC=$LASTEXITCODE"`, letter), 30*time.Minute).Stdout
	code := chkdskCodeRE.FindStringSubmatch(out)
	ok := code != nil && code[1] == "0" && strings.Contains(out, "found no problems")
	out = removeProgress(out)

	if ok || c.FS == nil {
		return ok, out
	}

	tolerated, why := c.FS.ToleratesChkdsk(out)

	if tolerated {
		c.Logf("chkdsk %s: %s", letter, why)
	} else if why != "" {
		out += "\n(" + why + ")"
	}

	return tolerated, out
}

// ExpectChkdsk fails the test if chkdsk finds any problems on a volume.
func (c *Ctx) ExpectChkdsk(letter string) {
	ok, out := c.Chkdsk(letter)

	c.Expect(ok, "chkdsk %s: reported problems:\n%s", letter, report.Tail(out, 3000))
}

// HostCheckFS checks a plaintext filesystem image on the host using FS.Check.
func (c *Ctx) HostCheckFS(img, what string) {
	ok, out, err := c.FS.Check(img)

	c.Must(err, "checking %s", what)
	c.Expect(ok, "%s: host %s check reported problems:\n%s", what, c.FS.Windows(), report.Tail(out, 2000))
}

// HostReadFS reads all files from a plaintext filesystem image on the host.
func (c *Ctx) HostReadFS(img string) image.Tree {
	t, err := c.FS.ReadFiles(img, c.Work)

	c.Must(err, "reading %s on host", img)

	return t
}

// removeProgress removes the progress messages that chkdsk prints repeatedly.
func removeProgress(out string) string {
	var lines []string

	for _, line := range strings.Split(strings.ReplaceAll(out, "\r", "\n"), "\n") {
		text := strings.TrimSpace(line)

		if text != "" && !strings.HasPrefix(text, "Progress:") && !strings.HasPrefix(text, "Phase duration") {
			lines = append(lines, strings.TrimRight(line, " "))
		}
	}

	return strings.Join(lines, "\n")
}
