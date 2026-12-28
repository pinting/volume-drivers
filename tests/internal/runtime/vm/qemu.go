// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/agent"
	"volume-drivers.test/internal/runtime/qmp"
)

// AgentAddress is where the guest's agent answers on the host.
var AgentAddress = fmt.Sprintf("127.0.0.1:%d", agent.Port)

// screenAddress is where VNC shows the guest's screen: display 0 (hardware.args).
const screenAddress = "127.0.0.1:5900"

// qemu is one QEMU process. It never restarts Windows: when the guest resets or powers off, QEMU pauses, and the
// next boot gets a new process (firmware and devices are sometimes stuck after a warm reset, and a new
// process gives the host the guest's memory back).
type qemu struct {
	dir string // where its sockets and logs are
	mon *qmp.Conn
	// up ends when the guest does: when Windows crashes, resets or powers off, or QEMU ends or can't go on.
	// Its cause says which
	up   context.Context
	down context.CancelCauseFunc

	mu    sync.Mutex
	state state
}

// state is what is known from QEMU's events.
type state struct {
	crash      string   // the bugcheck Windows reported
	parameters []uint64 // of the bugcheck
	ended      string   // why the guest has stopped for good: "guest-reset", "guest-shutdown", ...
	fault      string   // a failure of the host's (no space for the guest's disk)
}

// getQEMU returns the program: WLTEST_QEMU can name a patched one (tests/thirdparty/qemu-usb-storage.patch).
func getQEMU() string {
	return cmp.Or(os.Getenv("WLTEST_QEMU"), "qemu-system-x86_64")
}

// startQEMU starts a process whose files are in dir.
func startQEMU(dir string, h hardware) (*qemu, error) {
	if pid, ok := findQEMU(dir); ok {
		return nil, fmt.Errorf("QEMU runs already (process %d)", pid)
	}

	if err := waitPortsFree(); err != nil {
		return nil, err
	}

	for _, name := range []string{"qmp.sock", "qmp-cli.sock", "qemu.pid", "serial.log", "qemu.log"} {
		_ = os.Remove(filepath.Join(dir, name))
	}

	if err := createFirmwareVars(filepath.Join(dir, "firmware.fd")); err != nil {
		return nil, err
	}

	// (it returns as soon as the sockets are there)
	out, err := exec.Command(getQEMU(), h.args(dir)...).CombinedOutput()

	if err != nil {
		return nil, fmt.Errorf("failed to start QEMU: %w: %s%s", err, out, readLastWords(dir))
	}

	return connectQEMU(dir)
}

// waitPortsFree waits until QEMU can listen on its ports. The last QEMU's sockets may outlive its process for a moment.
func waitPortsFree() error {
	for _, address := range []string{AgentAddress, screenAddress} {
		if err := waitPortFree(address); err != nil {
			return err
		}
	}

	return nil
}

func waitPortFree(address string) error {
	var problem error

	free := wait.Until(30*time.Second, 50*time.Millisecond, func() bool {
		listener, err := net.Listen("tcp", address)

		if err != nil {
			problem = err

			return false
		}

		problem = listener.Close()

		return problem == nil
	})

	if !free {
		return fmt.Errorf("a port for QEMU is taken: %w", problem)
	}

	return nil
}

// countOutOfMemoryKills returns how many processes the host's kernel has killed for want of memory since it started (0 if
// it doesn't say). A QEMU that is killed leaves no last words.
func countOutOfMemoryKills() int {
	counters, _ := os.ReadFile("/proc/vmstat")

	for _, line := range strings.Split(string(counters), "\n") {
		if value, ok := strings.CutPrefix(line, "oom_kill "); ok {
			count, _ := strconv.Atoi(value)

			return count
		}
	}

	return 0
}

// readLastWords returns the end of QEMU's log, where its errors go (-D).
func readLastWords(dir string) string {
	log, err := os.ReadFile(filepath.Join(dir, "qemu.log"))

	if err != nil {
		return err.Error()
	}

	return report.Tail(string(log), 2000)
}

// createFirmwareVars makes the firmware's memory, unless Windows has started with it already.
func createFirmwareVars(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}

	data, err := os.ReadFile(firmwareVars)

	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0o644)
}

// connectQEMU takes over the QEMU that runs in dir.
func connectQEMU(dir string) (*qemu, error) {
	q, err := dialQEMU(dir, "qmp.sock")

	if err != nil {
		return nil, err
	}

	killedBefore := countOutOfMemoryKills()

	go func() {
		<-q.mon.Closed()

		if q.mon.Hung() {
			q.down(errors.New("QEMU hangs; its threads:\n" + q.describeThreads(readPID(dir))))

			return
		}

		killed := countOutOfMemoryKills() - killedBefore

		q.down(fmt.Errorf("QEMU has ended (processes that the host killed for want of memory meanwhile: %d): %s", killed, readLastWords(dir)))
	}()

	if status := q.status(); status == "shutdown" || status == "io-error" { // (it happened before)
		q.down(fmt.Errorf("QEMU's state is %q", status))
	}

	return q, nil
}

func dialQEMU(dir, socket string) (*qemu, error) {
	q := &qemu{dir: dir}
	q.up, q.down = context.WithCancelCause(context.Background())
	mon, err := qmp.Dial(filepath.Join(dir, socket), q.handleEvent)

	if err != nil {
		return nil, err
	}

	q.mon = mon

	return q, nil
}

func (q *qemu) handleEvent(e qmp.Event) {
	switch e.Name {
	case "GUEST_PANICKED":
		q.handleCrash(e)
	case "SHUTDOWN":
		q.handleShutdown(e)
	case "BLOCK_IO_ERROR":
		q.handleDiskError(e)
	}
}

func (q *qemu) handleCrash(e qmp.Event) {
	var data struct {
		Info struct {
			Arg1, Arg2, Arg3, Arg4, Arg5 uint64
		} `json:"info"`
	}

	_ = json.Unmarshal(e.Data, &data)
	i := data.Info
	crash := fmt.Sprintf("bugcheck 0x%X (%x, %x, %x, %x) at %s", i.Arg1, i.Arg2, i.Arg3, i.Arg4, i.Arg5, e.At.Format("15:04:05"))

	q.changeState(func(s *state) {
		s.crash = crash
		s.parameters = []uint64{i.Arg2, i.Arg3, i.Arg4, i.Arg5}
	})

	q.down(errors.New("Windows has crashed: " + crash))
}

func (q *qemu) handleShutdown(e qmp.Event) {
	var data struct {
		Reason string `json:"reason"`
	}

	_ = json.Unmarshal(e.Data, &data)

	q.changeState(func(s *state) { s.ended = cmp.Or(s.ended, data.Reason) })
	q.down(errors.New("Windows has gone down: " + data.Reason))
}

func (q *qemu) handleDiskError(e qmp.Event) {
	var data struct {
		Node    string `json:"node-name"`
		Device  string `json:"device"`
		Action  string `json:"action"`
		Reason  string `json:"reason"`
		NoSpace bool   `json:"nospace"`
	}

	if json.Unmarshal(e.Data, &data) != nil || !data.NoSpace && data.Action != "stop" {
		return // (the guest gets the error)
	}

	fault := fmt.Sprintf("QEMU can't write to a disk image (%s%s): %s", data.Device, data.Node, data.Reason)

	q.changeState(func(s *state) { s.fault = fault })
	q.down(errors.New(fault))
}

func (q *qemu) changeState(change func(s *state)) {
	q.mu.Lock()
	defer q.mu.Unlock()

	change(&q.state)
}

func (q *qemu) readState() state {
	q.mu.Lock()
	defer q.mu.Unlock()

	return q.state
}

// status is QEMU's run state ("running", "shutdown", "suspended", ...; "?" if it doesn't answer).
func (q *qemu) status() string {
	var st struct {
		Status string `json:"status"`
	}

	if q.mon.Call("query-status", nil, &st) != nil {
		return "?"
	}

	return st.Status
}

// waitStatus waits for one of the run states; returns the last one seen.
func (q *qemu) waitStatus(timeout time.Duration, want ...string) string {
	st := "?"

	wait.Until(timeout, 100*time.Millisecond, func() bool {
		st = q.status()

		return slices.Contains(want, st) || st == "?"
	})

	return st
}

// quit ends the process after it has written what it still holds of the guest's disk's image: a power cut for
// the guest, unless that is off. If QEMU has to be killed for it, the image can't be trusted any more.
func (q *qemu) quit() error {
	pid := readPID(q.dir)

	_, _ = q.mon.Cmd("stop", nil)
	_, _ = q.mon.Cmd("quit", nil) // (it may close the socket before it replies)
	ended := waitQEMUGone(q.dir, pid, time.Minute)

	q.mon.Close()

	if ended {
		_ = os.Remove(pidFile(q.dir))

		return nil
	}

	return errors.Join(errors.New("QEMU didn't quit: it had to be killed\n"+q.describeThreads(pid)), killProcess(q.dir, pid))
}

// kill ends the process at once. The guest's disk is lost with it.
func (q *qemu) kill() error {
	if q.mon != nil {
		q.mon.Close()
	}

	return killQEMU(q.dir)
}

// describeThreads describes what a hung QEMU waits for, without ptrace (Yama forbids attaching a debugger): each
// thread's state and what it sleeps in.
func (q *qemu) describeThreads(pid int) string {
	var b strings.Builder
	tasks, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*", pid))

	for _, t := range tasks {
		comm, _ := os.ReadFile(filepath.Join(t, "comm"))
		wchan, _ := os.ReadFile(filepath.Join(t, "wchan"))
		stat, _ := os.ReadFile(filepath.Join(t, "stat"))
		_, rest, _ := strings.Cut(string(stat), ") ")

		fmt.Fprintf(&b, "thread %s %-16s %s %s\n", filepath.Base(t), strings.TrimSpace(string(comm)), report.Head(rest, 1), wchan)
	}

	return b.String()
}
