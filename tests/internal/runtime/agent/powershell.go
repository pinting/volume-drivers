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

// EncodedCommand returns a script in the form used by PowerShell's -EncodedCommand (UTF-16LE in
// base64).
func EncodedCommand(script string) string {
	var data []byte

	for _, unit := range utf16.Encode([]rune(script)) {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}

	return base64.StdEncoding.EncodeToString(data)
}

// PSResult is the result of a PowerShell script. The exit code is 1 if the last statement has
// failed. The error stream has been converted from CLIXML to plain error messages.
type PSResult struct {
	Code   int
	Stdout string
	Stderr string
}

const clixmlHeader = "#< CLIXML"

var (
	clixmlObjects = regexp.MustCompile(`(?s)<Objs .*?(</Objs>|$)`)
	clixmlError   = regexp.MustCompile(`(?s)<S S="Error">(.*?)</S>`)
	clixmlEscape  = regexp.MustCompile(`_x([0-9A-Fa-f]{4})_`)
	xmlEntities   = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&", "&quot;", `"`, "&apos;", "'")
)

// cleanCLIXML converts PowerShell's serialized error stream to plain text. If it only contains
// progress records the result is empty. Any output of programs is in between the objects, and is
// kept.
func cleanCLIXML(stream string) string {
	if !strings.Contains(stream, clixmlHeader) {
		return stream
	}

	text := clixmlObjects.ReplaceAllStringFunc(strings.ReplaceAll(stream, clixmlHeader, ""), readErrors)

	return strings.TrimSpace(text)
}

func readErrors(objects string) string {
	var text strings.Builder

	for _, found := range clixmlError.FindAllStringSubmatch(objects, -1) {
		text.WriteString(found[1])
	}

	unescaped := clixmlEscape.ReplaceAllStringFunc(text.String(), func(escape string) string {
		char, _ := strconv.ParseUint(escape[2:6], 16, 16)

		return string(rune(char))
	})

	return xmlEntities.Replace(unescaped)
}
