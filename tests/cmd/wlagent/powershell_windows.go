// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"encoding/base64"
	"slices"

	"volume-drivers.test/internal/runtime/agent"
)

// powerShell is how PowerShell is started: it reads the script from its standard input, in base64, so neither its
// length nor its characters matter.
var powerShell = "powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " +
	agent.EncodedCommand("$s = [Console]::In.ReadToEnd(); "+
		"Invoke-Expression ([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($s.Trim())))")

// spare is a PowerShell that has started already and waits for its script: that takes most of the time of a
// short one. Each is used once.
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

// startPowerShell returns a PowerShell for a script of r, which the caller writes to its input.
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

	// (an installer may have changed the PATH since it was started)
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
