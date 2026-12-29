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

// stoppedByHost is the exit code of wltest if the host doesn't have enough memory.
const stoppedByHost = 3

// unableToRun is the exit code of wltest if it couldn't start at all, for instance because it's not
// allowed to write to /ram. The same would happen for all other parts, and it would look like
// everything had failed even though nothing was run.
const unableToRun = 4

// runPart runs those tests of a part that haven't passed yet. It doesn't return an error if some of
// them fail.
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

	stopped, err := wait(cmd, stop)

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

// wait waits for the tests to finish. It returns whether they had to be stopped, and their result.
func wait(cmd *exec.Cmd, stop <-chan os.Signal) (bool, error) {
	ended := make(chan error, 1)

	go func() { ended <- cmd.Wait() }()

	select {
	case <-stop:
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)

		return true, <-ended
	case err := <-ended:
		return false, err
	}
}

// prepareLog starts a new log for a part if its drivers have changed, as the results in the old one
// no longer apply.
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

// retire moves a part's log out of the way. Its results still count towards the hours.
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

// getSeed returns the seed for the random choices in a part's tests. This is the day on which its
// log was started, so it's different for each round, but doesn't change if a round is stopped and
// continued.
func (q queue) getSeed(p part) string {
	file := q.path(p.name + ".seed")

	if seed, err := os.ReadFile(file); err == nil {
		return string(seed)
	}

	seed := time.Now().UTC().Format("20060102")
	_ = os.WriteFile(file, []byte(seed), 0o644)

	return seed
}

// hasPassed returns whether a part has passed with the current version of the drivers.
func (q queue) hasPassed(p part) bool {
	version, err := os.ReadFile(q.path(p.name + ".ok"))

	return err == nil && string(version) == q.readVersion(p)
}

// readVersion returns the version of the drivers tested by a part, i.e. the last commits to their
// source. This doesn't include the parts of WinBtrfs used by Explorer and the command line for
// controlling the driver. If these change, B17, B25 and E20 are enough.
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
