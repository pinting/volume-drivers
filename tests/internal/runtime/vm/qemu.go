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

// AgentAddress is the address of the guest's agent on the host.
var AgentAddress = fmt.Sprintf("127.0.0.1:%d", agent.Port)

// screenAddress is the address for viewing the guest's screen using VNC, which is display 0 in
// hardware.args.
const screenAddress = "127.0.0.1:5900"

// qemu is a QEMU process. It never restarts Windows. If the guest resets or powers off, QEMU
// pauses, and the next boot uses a new process. The firmware and devices sometimes get stuck after
// a warm reset, and this also returns the guest's memory to the host.
type qemu struct {
	dir string // directory for its sockets and logs
	mon *qmp.Conn
	// up is a context that ends when Windows crashes, resets or powers off, or when QEMU exits or
	// can't continue. Its cause is the reason.
	up   context.Context
	down context.CancelCauseFunc

	mu    sync.Mutex
	state state
}

// state is what we know from QEMU's events.
type state struct {
	crash      string   // bugcheck reported by Windows
	parameters []uint64 // parameters of the bugcheck
	ended      string   // why the guest has stopped permanently: "guest-reset", "guest-shutdown", ...
	fault      string   // a problem on the host, i.e. no space for the guest's disk
}

// getQEMU returns the path of QEMU. WLTEST_QEMU can be set to a patched one
// (tests/thirdparty/qemu-usb-storage.patch).
func getQEMU() string {
	return cmp.Or(os.Getenv("WLTEST_QEMU"), "qemu-system-x86_64")
}

// startQEMU starts a process that uses the files in dir.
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

	// this returns once the sockets have been created
	out, err := exec.Command(getQEMU(), h.args(dir)...).CombinedOutput()

	if err != nil {
		return nil, fmt.Errorf("failed to start QEMU: %w: %s%s", err, out, readLastWords(dir))
	}

	return connectQEMU(dir)
}

// waitPortsFree waits until QEMU can use its ports. The sockets of the last QEMU can exist for a
// moment longer than the process.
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

// countOutOfMemoryKills returns how many processes the host's kernel has killed because of low
// memory since it was booted, or 0 if it doesn't say. If this happens to QEMU it doesn't get to log
// anything.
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

// readLastWords returns the end of QEMU's log, which contains its errors (-D).
func readLastWords(dir string) string {
	log, err := os.ReadFile(filepath.Join(dir, "qemu.log"))

	if err != nil {
		return err.Error()
	}

	return report.Tail(string(log), 2000)
}

// createFirmwareVars creates the firmware's variables, unless Windows has already been started with
// them.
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

// connectQEMU connects to the QEMU running in dir.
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

	if status := q.status(); status == "shutdown" || status == "io-error" { // this happened before we connected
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
		return // the guest gets the error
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

// status returns the state according to QEMU, i.e. "running", "shutdown", "suspended" etc., or "?"
// if it doesn't respond.
func (q *qemu) status() string {
	var st struct {
		Status string `json:"status"`
	}

	if q.mon.Call("query-status", nil, &st) != nil {
		return "?"
	}

	return st.Status
}

// waitStatus waits for one of these states. It returns the last one seen.
func (q *qemu) waitStatus(timeout time.Duration, want ...string) string {
	st := "?"

	wait.Until(timeout, 100*time.Millisecond, func() bool {
		st = q.status()

		return slices.Contains(want, st) || st == "?"
	})

	return st
}

// quit ends the process after it has written what it still has in memory for the guest's disk. For
// the guest this is a power cut, unless it's already off. If we have to kill QEMU, the image can't
// be used any more.
func (q *qemu) quit() error {
	pid := readPID(q.dir)

	_, _ = q.mon.Cmd("stop", nil)
	_, _ = q.mon.Cmd("quit", nil) // it might close the socket before replying
	ended := waitQEMUGone(q.dir, pid, time.Minute)

	q.mon.Close()

	if ended {
		_ = os.Remove(pidFile(q.dir))

		return nil
	}

	return errors.Join(errors.New("QEMU didn't quit: it had to be killed\n"+q.describeThreads(pid)), killProcess(q.dir, pid))
}

// kill ends the process immediately. This also loses the guest's disk.
func (q *qemu) kill() error {
	if q.mon != nil {
		q.mon.Close()
	}

	return killQEMU(q.dir)
}

// describeThreads describes what a hung QEMU is waiting for, i.e. the state of each thread and the
// kernel function that it's sleeping in. This doesn't use ptrace, as Yama doesn't allow us to
// attach a debugger.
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
