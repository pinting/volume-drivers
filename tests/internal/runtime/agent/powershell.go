// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package agent

import (
	"encoding/base64"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

// EncodedCommand returns PowerShell's -EncodedCommand form of script (UTF-16LE, base64).
func EncodedCommand(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))

	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}

	return base64.StdEncoding.EncodeToString(b)
}

// PSResult is a finished PowerShell script: its exit code (1 if the last statement failed),
// its output, and its error stream (PowerShell's CLIXML decoded to the error messages).
type PSResult struct {
	Code   int
	Stdout string
	Stderr string
}

var (
	clixmlError = regexp.MustCompile(`(?s)<S S="Error">(.*?)</S>`)
	clixmlEsc   = regexp.MustCompile(`_x([0-9A-Fa-f]{4})_`)
)

// cleanCLIXML turns PowerShell's serialized error stream into plain text; streams of
// progress records only become empty.
func cleanCLIXML(s string) string {
	if !strings.HasPrefix(s, "#< CLIXML") {
		return s
	}

	var b strings.Builder

	for _, m := range clixmlError.FindAllStringSubmatch(s, -1) {
		b.WriteString(m[1])
	}

	t := clixmlEsc.ReplaceAllStringFunc(b.String(), func(e string) string {
		v, _ := strconv.ParseUint(e[2:6], 16, 16)

		return string(rune(v))
	})

	r := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&", "&quot;", `"`, "&apos;", "'")

	return strings.TrimSpace(r.Replace(t))
}
