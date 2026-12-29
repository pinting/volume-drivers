// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/runtime/vm"
)

// stdUser is an account without administrator rights for the tests of access rights, created when
// needed.
const (
	stdUser = "wltest"
	stdPass = "WlTest-12345!"
)

// CreateStandardUser creates the standard user and returns a session for it.
func (c *Ctx) CreateStandardUser() *vm.Guest {
	c.RunPS(fmt.Sprintf("net user %s '%s' /add /y 2>&1 | Out-Null", stdUser, stdPass), 2*time.Minute)
	c.Defer(func() { c.RunPS("net user "+stdUser+" /delete", time.Minute) })

	u := c.Guest.As(stdUser, stdPass)
	r, err := u.RunPS("whoami; ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent())"+
		".IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)", 2*time.Minute)

	c.Must(err, "running as a standard user")
	c.Expect(strings.Contains(r.Stdout, stdUser) && strings.Contains(r.Stdout, "False"), "couldn't run as a standard user: %s %s", r.Stdout, r.Stderr)

	return u
}

// TryOpen opens a path as g with the given access (Read or ReadWrite) and reads 4 KiB. It returns
// "OPENED" or "DENIED ...".
func (c *Ctx) TryOpen(g *vm.Guest, path, access string) string {
	r, err := g.RunPS(fmt.Sprintf("try { $f = [IO.File]::Open('%s', 'Open', '%s', 'ReadWrite'); $b = New-Object byte[] 4096; "+
		"[void]$f.Read($b, 0, 4096); $f.Close(); 'OPENED' } catch { 'DENIED ' + $_.Exception.Message }", path, access), 2*time.Minute)

	c.Must(err, "opening %s", path)

	return r.Stdout
}
