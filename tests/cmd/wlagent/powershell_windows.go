// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"encoding/base64"
	"slices"

	"volume-drivers.test/internal/runtime/agent"
)

// powerShell is the command for starting PowerShell. It reads the script as base64 from its
// standard input, so that there are no restrictions on its length or characters.
var powerShell = "powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " +
	agent.EncodedCommand("$s = [Console]::In.ReadToEnd(); "+
		"Invoke-Expression ([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($s.Trim())))")

// spare is a PowerShell process that has already been started and is waiting for a script. For
// short scripts most of the time is spent on starting PowerShell. Each process is only used once.
type spare struct {
	process *process
	user    string
	pass    string
	env     []string
}

func (s *spare) discard() {
	s.process.kill()
	s.process.close()
}

func encodeScript(script string) []byte {
	text := "$ProgressPreference='SilentlyContinue'\n" + script

	return []byte(base64.StdEncoding.EncodeToString([]byte(text)) + "\r\n")
}

// startPowerShell returns a PowerShell process for running a script as described by r. The caller
// then writes the script to its input.
func (s *server) startPowerShell(r agent.Run) (*process, error) {
	who, err := logOn(r.User, r.Pass)

	if err != nil {
		return nil, err
	}

	env, err := who.createEnv(r.Env)

	if err != nil {
		who.close()

		return nil, err
	}

	ready := s.swapSpare(nil)

	if ready == nil {
		return start(who, powerShell, env, false, true)
	}

	// the PATH might have been changed by an installer since it was started
	ended, _ := ready.process.wait(0)

	if !ended && ready.user == r.User && ready.pass == r.Pass && slices.Equal(ready.env, env) {
		who.close()

		return ready.process, nil
	}

	ready.discard()

	return start(who, powerShell, env, false, true)
}

func (s *server) prepareSpare(user, pass string) {
	who, err := logOn(user, pass)

	if err != nil {
		return
	}

	env, err := who.createEnv(nil)

	if err != nil {
		who.close()

		return
	}

	started, err := start(who, powerShell, env, false, true)

	if err != nil {
		return
	}

	old := s.swapSpare(&spare{
		process: started,
		user:    user,
		pass:    pass,
		env:     env,
	})

	if old != nil {
		old.discard()
	}
}

func (s *server) swapSpare(next *spare) *spare {
	s.mu.Lock()
	defer s.mu.Unlock()

	old := s.spare
	s.spare = next

	return old
}
