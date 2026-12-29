// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// WinluksOpts are options of a winluks.exe run.
type WinluksOpts struct {
	Passphrase *string           // piped on stdin (one line)
	Env        map[string]string // environment variables
	Timeout    time.Duration
}

var rcLine = regexp.MustCompile(`WINLUKS_RC=(-?\d+)\s*`)

// Winluks runs winluks.exe with args; returns its exit code and output (stdout and stderr).
func (g *Guest) Winluks(args string, o WinluksOpts) (int, string, error) {
	if o.Timeout == 0 {
		o.Timeout = 10 * time.Minute
	}

	var b strings.Builder

	for k, v := range o.Env {
		fmt.Fprintf(&b, "$env:%s = %s\n", k, Quote(v))
	}

	b.WriteString("[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false\n")

	input := ""

	if o.Passphrase != nil {
		// PowerShell 5.1 pipes to native programs in ASCII unless told otherwise
		b.WriteString("$OutputEncoding = New-Object System.Text.UTF8Encoding $false\n")

		input = Quote(*o.Passphrase) + " | "
	}

	fmt.Fprintf(&b, "$out = %s& %s %s 2>&1\n", input, Quote(g.ToolDir+`\winluks.exe`), args)

	b.WriteString("$rc = $LASTEXITCODE\n$out | ForEach-Object { \"$_\" }\nWrite-Output \"WINLUKS_RC=$rc\"\n")

	r, err := g.RunPS(b.String(), o.Timeout)

	if err != nil {
		return -1, r.Stdout, err
	}

	code := -1

	found := rcLine.FindStringSubmatch(r.Stdout)

	if found != nil {
		code, _ = strconv.Atoi(found[1])
	}

	out := rcLine.ReplaceAllString(r.Stdout, "")

	if found == nil && strings.TrimSpace(r.Stderr) != "" { // (it didn't start: PowerShell knows why)
		out += "\n" + r.Stderr
	}

	return code, out, nil
}
