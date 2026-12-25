// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/agent"
)

// Spawn starts a process that goes on by itself; returns its PID, which stays its own until the next boot.
func (g *Guest) Spawn(cmdline string) (int, error) {
	p, err := g.m.agent().Spawn(agent.Run{Command: cmdline, User: g.User, Pass: g.pass})

	if err != nil {
		return 0, fmt.Errorf("starting %s: %w", report.Head(cmdline, 200), err)
	}

	return p.PID, nil
}

// RunInteractive runs a command elevated on the interactive desktop (session 1, the
// logged-on administrator), as a user would. With wait it returns the exit code.
func (g *Guest) RunInteractive(cmdline string, wait bool, timeout time.Duration) (int, error) {
	p, err := g.m.agent().Spawn(agent.Run{Command: "cmd.exe /c " + cmdline, Desktop: true})

	if err != nil || !wait {
		return 0, err
	}

	if p, err = g.m.agent().Process(p.PID, timeout); err == nil && p.Running {
		err = fmt.Errorf("%s didn't finish on the desktop", cmdline)
	}

	return p.Code, err
}

// Kill ends a process that Spawn started, and all that it started.
func (g *Guest) Kill(pid int) {
	_ = g.m.agent().Kill(pid)
}

// Alive reports whether a process that Spawn started still runs.
func (g *Guest) Alive(pid int) bool {
	return g.WaitExit(pid, 0) != nil
}

// WaitExit waits for a process that Spawn started to end. One of an earlier boot has.
func (g *Guest) WaitExit(pid int, limit time.Duration) error {
	p, err := g.m.agent().Process(pid, limit)

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err == nil && p.Running {
		err = fmt.Errorf("process %d still runs after %s", pid, limit)
	}

	return err
}

// Hold starts a program that keeps something open for up to an hour, as the PowerShell statements in script do (which
// have single quotes only), one a line, and returns its pid once it does. (.NET Framework's File.Open refuses device
// paths: raw volumes are held with blktest hold.)
func (g *Guest) Hold(script string) (int, error) {
	said := fmt.Sprintf(`%s\held-%d.txt`, g.ToolDir, time.Now().UnixNano())
	// (a line break would end the command)
	statements := strings.ReplaceAll(strings.TrimSpace(script), "\n", "; ")
	pid, err := g.Spawn(fmt.Sprintf(`cmd /c powershell -NoProfile -Command "$ErrorActionPreference = 'Stop'; %s; 'HELD'; Start-Sleep 3600" > %s 2>&1`, statements, said))

	if err != nil {
		return 0, err
	}

	var text string

	wait.Until(time.Minute, 100*time.Millisecond, func() bool {
		ended := !g.Alive(pid)
		text = g.ReadText(said)

		return ended || strings.Contains(text, "HELD")
	})

	if !strings.Contains(text, "HELD") {
		g.Kill(pid)

		return 0, fmt.Errorf("%s: %s", script, report.Tail(text, 1000))
	}

	return pid, nil
}

// OpenShared is the statement for Hold that opens a file for reading and writing, and shares it.
func OpenShared(path string) string {
	return `$f = [IO.File]::Open(` + Quote(path) + `, 'OpenOrCreate', 'ReadWrite', 'ReadWrite')`
}
