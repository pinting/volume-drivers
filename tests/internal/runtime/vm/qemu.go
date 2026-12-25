// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/agent"
	"volume-drivers.test/internal/runtime/qmp"
)

const (
	firmware     = "/usr/share/OVMF/OVMF_CODE_4M.fd"
	firmwareVars = "/usr/share/OVMF/OVMF_VARS_4M.fd"
)

// AgentAddress is where the guest's agent answers on the host.
var AgentAddress = fmt.Sprintf("127.0.0.1:%d", agent.Port)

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
	crash string // the bugcheck Windows reported
	ended string // why the guest has stopped for good: "guest-reset", "guest-shutdown", ...
	fault string // a failure of the host's (no space for the guest's disk)
}

// hardware is what a QEMU is started with.
type hardware struct {
	disk   string // the system disk
	boot   string // a USB stick to boot from while that one is empty
	cdrom  string
	memory int // MiB
	cpus   int
	paused bool // the processors wait for "cont"
}

func pidFile(dir string) string {
	return filepath.Join(dir, "qemu.pid")
}
func readPID(dir string) int {
	b, _ := os.ReadFile(pidFile(dir))
	p, _ := strconv.Atoi(strings.TrimSpace(string(b)))

	return p
}

// alive reports whether a process of the host runs and is the QEMU of dir.
func alive(dir string) (pid int, ok bool) {
	if pid = readPID(dir); pid <= 0 {
		return 0, false
	}

	cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))

	if err != nil {
		return pid, false
	}

	if len(cmdline) == 0 { // it is ending: its memory is gone, and the command line with it
		return pid, ending(pid)
	}

	return pid, strings.Contains(string(cmdline), pidFile(dir))
}

// ending reports whether a process without memory may still have its ports and files: until its last thread has ended.
// The first one is a zombie before that, if it ended earlier than the others.
func ending(pid int) bool {
	threads, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/stat", pid))

	return slices.ContainsFunc(threads, func(file string) bool {
		stat, err := os.ReadFile(file)
		_, state, _ := strings.Cut(string(stat), ") ")

		return err == nil && !strings.HasPrefix(state, "Z") && !strings.HasPrefix(state, "X")
	})
}

func (h hardware) args(dir string) []string {
	args := []string{
		"-name", "volume-drivers", "-enable-kvm", "-machine", "q35,accel=kvm", "-nodefaults",
		"-global", "ICH9-LPC.disable_s3=0", "-global", "ICH9-LPC.disable_s4=0",
		"-cpu", "host,hv_relaxed,hv_spinlocks=0x1fff,hv_vapic,hv_time,hv_vpindex,hv_synic,hv_stimer,hv_reset,hv_crash",
		"-smp", fmt.Sprintf("%d,sockets=1,cores=%[1]d,threads=1", h.cpus), "-m", fmt.Sprintf("%dM", h.memory),
		"-drive", "if=pflash,format=raw,unit=0,readonly=on,file=" + firmware,
		"-drive", "if=pflash,format=raw,unit=1,file=" + filepath.Join(dir, "firmware.fd"),
		// the layers are thrown away sooner or later: nothing has to survive a crash of the host. What the
		// guest frees on C: is freed in the layer (rotation_rate=1: an SSD, which Windows trims)
		"-drive", "id=disk0,if=none,file=" + h.disk + ",format=qcow2,cache=unsafe,discard=unmap,detect-zeroes=unmap",
		"-device", "ide-hd,drive=disk0,bus=ide.0,bootindex=1,rotation_rate=1",
		"-netdev", fmt.Sprintf("user,id=net0,hostfwd=tcp:%s-:%d", AgentAddress, agent.Port), "-device", "e1000e,netdev=net0",
		"-vga", "std", "-display", "vnc=127.0.0.1:0", "-device", "qemu-xhci,id=xhci", "-device", "usb-tablet,bus=xhci.0",
		"-device", "pcie-root-port,id=rp1,chassis=1,slot=1", "-device", "pcie-root-port,id=rp2,chassis=2,slot=2",
		"-qmp", "unix:" + filepath.Join(dir, "qmp.sock") + ",server=on,wait=off",
		"-qmp", "unix:" + filepath.Join(dir, "qmp-cli.sock") + ",server=on,wait=off", // wlvm's
		"-serial", "file:" + filepath.Join(dir, "serial.log"), "-rtc", "base=utc", "-msg", "timestamp=on",
		"-action", "reboot=shutdown,shutdown=pause,panic=none",
		"-D", filepath.Join(dir, "qemu.log"), "-d", "guest_errors",
		"-daemonize", "-pidfile", pidFile(dir),
	}

	if h.boot != "" {
		args = append(args, "-drive", "id=boot,if=none,file="+h.boot+",format=raw,cache=unsafe", "-device", "usb-storage,bus=xhci.0,drive=boot,removable=on,bootindex=0")
	}

	if h.cdrom != "" {
		args = append(args, "-drive", "id=cd,if=none,file="+h.cdrom+",media=cdrom,readonly=on", "-device", "ide-cd,drive=cd,bus=ide.2")
	}

	if h.paused {
		args = append(args, "-S")
	}

	return args
}

// startQEMU starts a process whose files are in dir.
func startQEMU(dir string, h hardware) (*qemu, error) {
	if pid, ok := alive(dir); ok {
		return nil, fmt.Errorf("QEMU runs already (process %d)", pid)
	}

	for _, f := range []string{"qmp.sock", "qmp-cli.sock", "qemu.pid", "serial.log", "qemu.log"} {
		_ = os.Remove(filepath.Join(dir, f))
	}

	if _, err := os.Stat(filepath.Join(dir, "firmware.fd")); err != nil {
		b, err := os.ReadFile(firmwareVars)

		if err != nil {
			return nil, err
		}

		if err := os.WriteFile(filepath.Join(dir, "firmware.fd"), b, 0o644); err != nil {
			return nil, err
		}
	}

	// (it returns as soon as the sockets are there)
	if out, err := exec.Command("qemu-system-x86_64", h.args(dir)...).CombinedOutput(); err != nil {
		log, _ := os.ReadFile(filepath.Join(dir, "qemu.log")) // (-D: that's where its errors go)

		return nil, fmt.Errorf("starting QEMU: %w: %s", err, report.Tail(string(out)+string(log), 2000))
	}

	return connect(dir)
}

// connect takes over the QEMU that runs in dir.
func connect(dir string) (q *qemu, err error) {
	q = &qemu{dir: dir}
	q.up, q.down = context.WithCancelCause(context.Background())

	if q.mon, err = qmp.Dial(filepath.Join(dir, "qmp.sock"), q.event); err != nil {
		return nil, err
	}

	go func() {
		<-q.mon.Closed()
		q.down(errors.New("QEMU has ended"))
	}()

	if st := q.status(); st == "shutdown" || st == "io-error" { // (it happened before)
		q.down(fmt.Errorf("QEMU's state is %q", st))
	}

	return q, nil
}

func (q *qemu) event(e qmp.Event) {
	q.mu.Lock()
	defer q.mu.Unlock()

	switch e.Name {
	case "GUEST_PANICKED":
		var d struct {
			Info struct {
				Arg1, Arg2, Arg3, Arg4, Arg5 uint64
			} `json:"info"`
		}

		_ = json.Unmarshal(e.Data, &d)
		i := d.Info
		q.crash = fmt.Sprintf("bugcheck 0x%X (%x, %x, %x, %x) at %s", i.Arg1, i.Arg2, i.Arg3, i.Arg4, i.Arg5, e.At.Format("15:04:05"))

		q.down(errors.New("Windows has crashed: " + q.crash))
	case "SHUTDOWN":
		var d struct {
			Reason string `json:"reason"`
		}

		_ = json.Unmarshal(e.Data, &d)

		if q.ended == "" {
			q.ended = d.Reason
		}

		q.down(errors.New("Windows has gone down: " + d.Reason))
	case "BLOCK_IO_ERROR":
		var d struct {
			Node    string `json:"node-name"`
			Device  string `json:"device"`
			Action  string `json:"action"`
			Reason  string `json:"reason"`
			NoSpace bool   `json:"nospace"`
		}

		if json.Unmarshal(e.Data, &d) == nil && (d.NoSpace || d.Action == "stop") {
			q.fault = fmt.Sprintf("QEMU can't write to a disk image (%s%s): %s", d.Device, d.Node, d.Reason)

			q.down(errors.New(q.fault))
		}
	}
}

// state returns what is known from the events.
func (q *qemu) state() (crash, ended, fault string) {
	q.mu.Lock()
	defer q.mu.Unlock()

	return q.crash, q.ended, q.fault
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
	_, _ = q.mon.Cmd("stop", nil)
	_, _ = q.mon.Cmd("quit", nil) // (it may close the socket before it replies)
	ended := wait.Until(time.Minute, 20*time.Millisecond, func() bool { _, ok := alive(q.dir); return !ok })

	q.mon.Close()

	if ended {
		_ = os.Remove(pidFile(q.dir))

		return nil
	}

	return errors.Join(errors.New("QEMU didn't quit: it had to be killed\n"+q.threads()), q.kill())
}

// kill ends the process at once. The guest's disk is lost with it.
func (q *qemu) kill() error {
	if q.mon != nil {
		q.mon.Close()
	}

	return killQEMU(q.dir)
}

func killQEMU(dir string) error {
	pid, ok := alive(dir)

	if !ok {
		return nil
	}

	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}

	if !wait.Until(30*time.Second, 20*time.Millisecond, func() bool { _, ok := alive(dir); return !ok }) {
		return fmt.Errorf("QEMU (process %d) doesn't end", pid)
	}

	_ = os.Remove(pidFile(dir))

	return nil
}

// threads describes what a hung QEMU waits for, without ptrace (Yama forbids attaching a debugger): each
// thread's state and what it sleeps in.
func (q *qemu) threads() string {
	var b strings.Builder
	tasks, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*", readPID(q.dir)))

	for _, t := range tasks {
		comm, _ := os.ReadFile(filepath.Join(t, "comm"))
		wchan, _ := os.ReadFile(filepath.Join(t, "wchan"))
		stat, _ := os.ReadFile(filepath.Join(t, "stat"))
		_, rest, _ := strings.Cut(string(stat), ") ")

		fmt.Fprintf(&b, "thread %s %-16s %s %s\n", filepath.Base(t), strings.TrimSpace(string(comm)), report.Head(rest, 1), wchan)
	}

	return b.String()
}
