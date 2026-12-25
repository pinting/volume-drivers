// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command wlqueue runs all the integration tests in the VM, part by part and round after round,
// and keeps STATE.txt in the repository's root up to date.
//
//	wlqueue start   run in the background (nothing if it runs already)
//	wlqueue stop    stop it; the running test starts over next time
//	wlqueue run     run in the foreground
//	wlqueue state   write STATE.txt once
//	wlqueue hours   hours of tests done, in all rounds whose logs are here
//
// The parts are the lines of tests/queue.txt. A part's log is build/logs/<part>.log; one that passed
// has a <part>.ok. A part that is started again skips the tests its log says passed, unless a driver
// changed since: then all of it runs again, with another seed. What failed gets one more try at the end of the round;
// after a round in which everything passed the logs move to build/logs/round-<date>, and the next
// one starts. After a round with failures the queue stops, for somebody to look at them.
// build/logs/handover.txt (goal, rules, next tasks) and notes.txt are copied into STATE.txt.
package main

import (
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

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: wlqueue start|stop|run|state|hours")
		os.Exit(2)
	}

	exe, err := os.Executable()

	check(err)

	q := queue{root: filepath.Dir(filepath.Dir(exe))} // build/wlqueue
	q.logs = filepath.Join(q.root, "build", "logs")

	check(os.MkdirAll(q.logs, 0o755))

	switch os.Args[1] {
	case "start":
		check(q.start(exe))
	case "stop":
		check(q.stop())
	case "run":
		check(q.run())
	case "state":
		check(q.writeState())
	case "hours":
		fmt.Printf("%.1f\n", q.hours())
	default:
		check(fmt.Errorf("unknown command %q", os.Args[1]))
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "wlqueue:", err)
		os.Exit(1)
	}
}

// pid returns the process of the running queue, or 0.
func (q queue) pid() int {
	b, _ := os.ReadFile(q.path("queue.pid"))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))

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
	if pid := q.pid(); pid != 0 {
		fmt.Println("runs already, process", pid)

		return nil
	}

	out, err := os.OpenFile(q.path("queue.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)

	if err != nil {
		return err
	}

	defer out.Close()

	cmd := exec.Command(exe, "run")
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	return cmd.Start()
}

func (q queue) stop() error {
	pid := q.pid()

	if pid == 0 {
		return fmt.Errorf("it isn't running")
	}

	return syscall.Kill(pid, syscall.SIGTERM) // (it ends the running test first)
}

func (q queue) logf(format string, args ...any) {
	fmt.Printf("%s %s\n", time.Now().UTC().Format("01-02 15:04:05"), fmt.Sprintf(format, args...))
}

func (q queue) run() error {
	if pid := q.pid(); pid != 0 {
		return fmt.Errorf("runs already, process %d", pid)
	}

	if err := os.WriteFile(q.path("queue.pid"), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		return err
	}

	defer os.Remove(q.path("queue.pid"))

	stop := make(chan os.Signal, 1)

	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)

	for {
		passed, err := q.round(stop)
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

// round runs every part that has not passed yet, and what failed once more at the end.
func (q queue) round(stop <-chan os.Signal) (passed bool, err error) {
	for try := 1; try <= 2; try++ {
		tried := map[string]bool{}

		for {
			parts, err := q.plan()

			if err != nil {
				return false, err
			}

			var next *part

			for i, p := range parts {
				if !tried[p.name] && !q.passed(p) {
					next = &parts[i]

					break
				}
			}

			if next == nil {
				break
			}

			tried[next.name] = true

			if err := q.runPart(*next, stop); err != nil {
				return false, err
			}
		}

		if len(tried) == 0 {
			return true, nil
		}
	}

	parts, err := q.plan()

	for _, p := range parts {
		if !q.passed(p) {
			return false, err
		}
	}

	return true, err
}

func (q queue) runPart(p part, stop <-chan os.Signal) error {
	// a log of other drivers says nothing about these ones
	version := q.version(p)

	if old, err := os.ReadFile(q.path(p.name + ".version")); err == nil && string(old) != version {
		if err := q.retire(p); err != nil {
			return err
		}
	}

	if err := os.WriteFile(q.path(p.name+".version"), []byte(version), 0o644); err != nil {
		return err
	}

	log, err := os.OpenFile(q.path(p.name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)

	if err != nil {
		return err
	}

	defer log.Close()

	args := append([]string{"run", "--keep-going", "--seed", q.seed(p)}, p.withSkip(passedTests(q.results(p.name)))...)
	cmd := exec.Command(filepath.Join(q.root, "build", "wltest"), args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = q.root, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		return err
	}

	q.logf("%s (%s): wltest %s", p.name, version, strings.Join(args, " "))

	_ = os.WriteFile(q.path("current"), []byte(p.name), 0o644)

	defer os.Remove(q.path("current"))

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

			<-ended
			q.logf("%s: stopped", p.name)

			return fmt.Errorf("stopped")
		case err := <-ended:
			q.logf("%s: %s", p.name, map[bool]string{true: "passed", false: fmt.Sprint("failed: ", err)}[err == nil])

			if err == nil {
				return os.WriteFile(q.path(p.name+".ok"), []byte(version), 0o644)
			}

			if cmd.ProcessState.ExitCode() == stoppedByHost {
				return fmt.Errorf("wltest found no room on the host for more tests: see the end of %s.log", p.name)
			}

			return nil
		}
	}
}

// seed is what the random choices of a part's tests come from: the day its log was begun, so that every round makes
// others, and one that is stopped and continued doesn't.
func (q queue) seed(p part) string {
	file := q.path(p.name + ".seed")
	b, err := os.ReadFile(file)

	if err != nil {
		b = []byte(time.Now().UTC().Format("20060102"))
		_ = os.WriteFile(file, b, 0o644)
	}

	return string(b)
}

// stoppedByHost is wltest's exit code when the host is short of memory, or too much was written to its SSDs.
const stoppedByHost = 3

// passed says whether a part passed with the drivers as they are now.
func (q queue) passed(p part) bool {
	b, err := os.ReadFile(q.path(p.name + ".ok"))

	return err == nil && string(b) == q.version(p)
}

// version names the drivers a part tests: the last commits of their source. What Explorer and the command line use to
// control WinBtrfs is no part of its driver: B17, B25 and E20 are enough for a change there.
func (q queue) version(p part) string {
	var v []string

	for _, d := range p.drivers() {
		out, err := exec.Command("git", "-C", filepath.Join(q.root, d), "log", "-1", "--format=%h", "--", "src", ":(exclude)src/cli", ":(exclude)src/shellext", ":(exclude)src/*.inf").Output()

		if err != nil {
			out = []byte("?")
		}

		v = append(v, d+" "+strings.TrimSpace(string(out)))
	}

	return strings.Join(v, ", ")
}

// retire moves a part's log out of the way (its results still count for the hours).
func (q queue) retire(p part) error {
	_ = os.Remove(q.path(p.name + ".ok"))
	_ = os.Remove(q.path(p.name + ".seed"))

	if err := os.MkdirAll(q.path("old"), 0o755); err != nil {
		return err
	}

	err := os.Rename(q.path(p.name+".log"), q.path(filepath.Join("old", p.name+"."+time.Now().UTC().Format("0102-1504")+".log")))

	if os.IsNotExist(err) {
		return nil
	}

	return err
}

func (q queue) archive(dir string) error {
	parts, err := q.plan()

	if err != nil {
		return err
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	for _, p := range parts {
		for _, ext := range []string{".log", ".ok", ".version", ".seed"} {
			if err := os.Rename(q.path(p.name+ext), filepath.Join(dir, p.name+ext)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}

	return nil
}
