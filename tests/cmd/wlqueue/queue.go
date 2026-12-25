// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type queue struct {
	root string // of the repository
	logs string
}

func (q queue) path(name string) string {
	return filepath.Join(q.logs, name)
}

// findProcess returns the process of the running queue, or 0.
func (q queue) findProcess() int {
	file, _ := os.ReadFile(q.path("queue.pid"))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(file)))

	if pid == 0 {
		return 0
	}

	cmdline, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))

	if !strings.Contains(string(cmdline), "wlqueue\x00run") {
		return 0
	}

	return pid
}

func (q queue) start(exe string) error {
	if pid := q.findProcess(); pid != 0 {
		fmt.Println("runs already, process", pid)

		return nil
	}

	out, err := os.OpenFile(q.path("queue.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)

	if err != nil {
		return err
	}

	defer out.Close()

	cmd := exec.Command(exe, "run")
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	return cmd.Start()
}

func (q queue) stop() error {
	pid := q.findProcess()

	if pid == 0 {
		return errors.New("it isn't running")
	}

	return syscall.Kill(pid, syscall.SIGTERM) // (it ends the running test first)
}

func (q queue) logf(format string, args ...any) {
	fmt.Printf("%s %s\n", time.Now().UTC().Format("01-02 15:04:05"), fmt.Sprintf(format, args...))
}

func (q queue) run() error {
	if pid := q.findProcess(); pid != 0 {
		return fmt.Errorf("runs already, process %d", pid)
	}

	if err := os.WriteFile(q.path("queue.pid"), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		return err
	}

	defer os.Remove(q.path("queue.pid"))

	stop := make(chan os.Signal, 1)

	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)

	for {
		passed, err := q.runRound(stop)
		_ = q.writeState()

		if err != nil {
			q.logf("%v", err)

			return err
		}

		if !passed {
			q.logf("the round is over; some parts failed: see STATE.txt")

			return nil
		}

		dir := q.path("round-" + time.Now().UTC().Format("20060102-1504"))

		if err := q.archive(dir); err != nil {
			return err
		}

		q.logf("everything passed (logs: %s): the next round", dir)
	}
}

// runRound runs every part that has not passed yet, and what failed once more at the end. It returns whether all
// passed.
func (q queue) runRound(stop <-chan os.Signal) (bool, error) {
	for range 2 {
		if err := q.runWaiting(stop); err != nil {
			return false, err
		}
	}

	next, err := q.findNext(nil)

	return next == nil, err
}

// runWaiting runs every part that has not passed yet once.
func (q queue) runWaiting(stop <-chan os.Signal) error {
	tried := map[string]bool{}

	for {
		next, err := q.findNext(tried)

		if err != nil || next == nil {
			return err
		}

		tried[next.name] = true

		if err := q.runPart(*next, stop); err != nil {
			return err
		}
	}
}

// findNext returns the first part that hasn't passed, but for those tried; nil if there is none. (The plan is read
// each time: somebody may have changed it.)
func (q queue) findNext(tried map[string]bool) (*part, error) {
	parts, err := q.readPlan()

	if err != nil {
		return nil, err
	}

	for _, p := range parts {
		if !tried[p.name] && !q.hasPassed(p) {
			return &p, nil
		}
	}

	return nil, nil
}

// archive moves the logs of a round that is over.
func (q queue) archive(dir string) error {
	parts, err := q.readPlan()

	if err != nil {
		return err
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	for _, p := range parts {
		for _, ext := range []string{".log", ".ok", ".version", ".seed"} {
			err := os.Rename(q.path(p.name+ext), filepath.Join(dir, p.name+ext))

			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}

	return nil
}
