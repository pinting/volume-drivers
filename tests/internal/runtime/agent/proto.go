// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package agent is the host's side of wlagent, the service that runs the tests' commands in the
// guest (cmd/wlagent), and the protocol the two speak: HTTP over QEMU's port forwarding.
//
//	GET  /status                          Status
//	POST /run      Run                    frames until the process has ended
//	POST /spawn    Run                    Process: it goes on by itself
//	GET  /process?pid=N&wait=MS           Process
//	POST /kill?pid=N                      ends a process with all its children
//	PUT  /file?path=P&sha256=H            writes a file, whole or not at all
//	GET  /file?path=P                     reads one
//	PUT  /tree?path=P                     replaces a folder by the tar stream in the body
//
// While a command runs the agent sends a frame every few seconds, whether there is output or not. So the
// host can tell a slow command from a guest that is gone, and needn't wait for a timeout to learn of it.
package agent

import (
	"encoding/binary"
	"fmt"
	"io"
	"time"
)

// Port is where the agent listens in the guest.
const Port = 5990

// Frame types of a /run reply: a type byte, the payload's length (32 bits, big endian) and the payload.
const (
	FrameStdout = 'o'
	FrameStderr = 'e'
	FrameAlive  = '.' // no payload
	FrameExit   = 'x' // Exit, as JSON; the last frame
)

const (
	// Heartbeat is how often a frame comes at least.
	Heartbeat = 2 * time.Second
	// Silence is how long the host waits for one before it takes the guest for dead. Generous: a guest whose
	// disks or memory are being tortured can stall for a while.
	Silence = 90 * time.Second

	maxFrame = 1 << 20
)

// Run is a process to start.
type Run struct {
	Script  string            // a PowerShell script, or
	Command string            // a command line
	User    string            // whose account it runs in
	Pass    string            //
	Desktop bool              // on the desktop of the user who is logged on, elevated, instead of in the background
	Stdin   []byte            // Command only
	Env     map[string]string // on top of the user's own
	Timeout time.Duration     // 0: none
}

// Exit is how a process of /run ended.
type Exit struct {
	Code     int
	TimedOut bool   // it was ended for that
	Stuck    bool   // it can't be ended: a request of its never comes back from a driver
	Error    string // it couldn't be run
}

// Process is one that was started with /spawn.
type Process struct {
	PID     int
	Running bool
	Code    int
}

// Status describes the guest.
type Status struct {
	Boot    string // an ID that every boot has its own of
	Uptime  time.Duration
	Ready   bool   // Windows has started its services and the user is logged on
	Waiting string // for what, if not
	Version string // the agent's (a hash of its program)
}

// WriteFrame sends one frame.
func WriteFrame(w io.Writer, typ byte, payload []byte) error {
	for {
		part := payload[:min(len(payload), maxFrame)]
		payload = payload[len(part):]
		b := make([]byte, 5, 5+len(part))
		b[0] = typ

		binary.BigEndian.PutUint32(b[1:], uint32(len(part)))

		if _, err := w.Write(append(b, part...)); err != nil {
			return err
		}

		if len(payload) == 0 {
			return nil
		}
	}
}

// ReadFrame receives one frame.
func ReadFrame(r io.Reader) (typ byte, payload []byte, err error) {
	var h [5]byte

	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}

	n := binary.BigEndian.Uint32(h[1:])

	if n > maxFrame {
		return 0, nil, fmt.Errorf("agent: a frame of %d bytes", n)
	}

	payload = make([]byte, n)
	_, err = io.ReadFull(r, payload)

	return h[0], payload, err
}
