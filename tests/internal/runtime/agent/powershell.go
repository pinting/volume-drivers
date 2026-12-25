// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package agent

import (
	"encoding/base64"
	"encoding/binary"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

// EncodedCommand returns PowerShell's -EncodedCommand form of script (UTF-16LE, base64).
func EncodedCommand(script string) string {
	var data []byte

	for _, unit := range utf16.Encode([]rune(script)) {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}

	return base64.StdEncoding.EncodeToString(data)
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
func cleanCLIXML(stream string) string {
	if !strings.HasPrefix(stream, "#< CLIXML") {
		return stream
	}

	var text strings.Builder

	for _, found := range clixmlError.FindAllStringSubmatch(stream, -1) {
		text.WriteString(found[1])
	}

	unescaped := clixmlEsc.ReplaceAllStringFunc(text.String(), func(escape string) string {
		char, _ := strconv.ParseUint(escape[2:6], 16, 16)

		return string(rune(char))
	})

	entities := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&", "&quot;", `"`, "&apos;", "'")

	return strings.TrimSpace(entities.Replace(unescaped))
}
