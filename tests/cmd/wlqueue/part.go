// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// stoppedByHost is wltest's exit code when the host is short of memory, or too much was written to its SSDs.
const stoppedByHost = 3

// unableToRun is its exit code when it couldn't even begin, as with a /ram that it may not write to: so it would be with
// every other part, and a round in which nothing ran would look like one in which everything failed.
const unableToRun = 4

// runPart runs a part's tests that haven't passed yet. That some fail is no error.
func (q queue) runPart(p part, stop <-chan os.Signal) error {
	version := q.readVersion(p)

	if err := q.prepareLog(p, version); err != nil {
		return err
	}

	log, err := os.OpenFile(q.path(p.name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)

	if err != nil {
		return err
	}

	defer log.Close()

	args := []string{"run", "--keep-going", "--seed", q.getSeed(p)}
	args = append(args, p.withSkip(listPassed(q.readResults(p.name)))...)
	cmd := exec.Command(filepath.Join(q.root, "build", "wltest"), args...)
	cmd.Dir = q.root
	cmd.Stdout = log
	cmd.Stderr = log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		return err
	}

	q.logf("%s (%s): wltest %s", p.name, version, strings.Join(args, " "))

	_ = os.WriteFile(q.path("current"), []byte(p.name), 0o644)

	defer os.Remove(q.path("current"))

	stopped, err := q.wait(cmd, stop)

	if stopped {
		q.logf("%s: stopped", p.name)

		return errors.New("stopped")
	}

	if err == nil {
		q.logf("%s: passed", p.name)

		return os.WriteFile(q.path(p.name+".ok"), []byte(version), 0o644)
	}

	q.logf("%s: failed: %v", p.name, err)

	if cmd.ProcessState.ExitCode() == stoppedByHost {
		return fmt.Errorf("wltest found no room on the host for more tests: see the end of %s.log", p.name)
	}

	if cmd.ProcessState.ExitCode() == unableToRun {
		return fmt.Errorf("wltest can't run here: see the end of %s.log", p.name)
	}

	return nil
}

// wait keeps STATE.txt up to date until the tests have ended. It returns whether they had to, and how they did.
func (q queue) wait(cmd *exec.Cmd, stop <-chan os.Signal) (bool, error) {
	ended := make(chan error, 1)

	go func() { ended <- cmd.Wait() }()

	tick := time.NewTicker(30 * time.Second)

	defer tick.Stop()

	for {
		_ = q.writeState()

		select {
		case <-tick.C:
		case <-stop:
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)

			return true, <-ended
		case err := <-ended:
			return false, err
		}
	}
}

// prepareLog has a part start a new log if its drivers have changed: a log of other ones says nothing about these.
func (q queue) prepareLog(p part, version string) error {
	file := q.path(p.name + ".version")
	old, err := os.ReadFile(file)

	if err == nil && string(old) != version {
		if err := q.retire(p); err != nil {
			return err
		}
	}

	return os.WriteFile(file, []byte(version), 0o644)
}

// retire moves a part's log out of the way (its results still count for the hours).
func (q queue) retire(p part) error {
	_ = os.Remove(q.path(p.name + ".ok"))
	_ = os.Remove(q.path(p.name + ".seed"))

	if err := os.MkdirAll(q.path("old"), 0o755); err != nil {
		return err
	}

	name := p.name + "." + time.Now().UTC().Format("0102-1504") + ".log"
	err := os.Rename(q.path(p.name+".log"), filepath.Join(q.path("old"), name))

	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	return err
}

// getSeed returns what the random choices of a part's tests come from: the day its log was begun, so that every round
// makes others, and one that is stopped and continued doesn't.
func (q queue) getSeed(p part) string {
	file := q.path(p.name + ".seed")

	if seed, err := os.ReadFile(file); err == nil {
		return string(seed)
	}

	seed := time.Now().UTC().Format("20060102")
	_ = os.WriteFile(file, []byte(seed), 0o644)

	return seed
}

// hasPassed says whether a part passed with the drivers as they are now.
func (q queue) hasPassed(p part) bool {
	version, err := os.ReadFile(q.path(p.name + ".ok"))

	return err == nil && string(version) == q.readVersion(p)
}

// readVersion names the drivers a part tests: the last commits of their source. What Explorer and the command line use
// to control WinBtrfs is no part of its driver: B17, B25 and E20 are enough for a change there.
func (q queue) readVersion(p part) string {
	var versions []string

	for _, driver := range p.listDrivers() {
		out, err := exec.Command("git", "-C", filepath.Join(q.root, driver), "log", "-1", "--format=%h",
			"--", "src", ":(exclude)src/cli", ":(exclude)src/shellext", ":(exclude)src/*.inf").Output()

		if err != nil {
			out = []byte("?")
		}

		versions = append(versions, driver+" "+strings.TrimSpace(string(out)))
	}

	return strings.Join(versions, ", ")
}
