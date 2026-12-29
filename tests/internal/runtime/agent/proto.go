// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package agent is the host's side of wlagent (cmd/wlagent), the service that runs the tests'
// commands in the guest, and defines the protocol. This is HTTP using QEMU's port forwarding:
//
//	GET  /status                          Status
//	POST /run      Run                    frames until the process has ended
//	POST /spawn    Run                    Process, which keeps running in the background
//	GET  /process?pid=N&wait=MS           Process
//	POST /kill?pid=N                      kills a process and all of its children
//	PUT  /file?path=P&sha256=H            writes a file, either completely or not at all
//	GET  /file?path=P                     reads a file
//	PUT  /tree?path=P                     replaces a directory with the tar stream in the body
//
// While a command is running the agent sends a frame every few seconds, even if there's no output.
// This way the host can tell a slow command from a guest that's gone, without having to wait for a
// timeout.
package agent

import (
	"encoding/binary"
	"fmt"
	"io"
	"time"
)

// Port is the agent's port in the guest.
const Port = 5990

// Types of frames in the reply to /run. A frame consists of a type byte, the length of the payload
// (32 bits, big-endian) and the payload.
const (
	FrameStdout = 'o'
	FrameStderr = 'e'
	FrameAlive  = '.' // has no payload
	FrameExit   = 'x' // Exit as JSON, always the last frame
)

const (
	// Heartbeat is the maximum time between frames.
	Heartbeat = 2 * time.Second
	// Silence is how long the host waits for a frame before assuming that the guest is dead. This is a
	// generous limit, as a guest can stall for a while if we're torturing its disks or memory.
	Silence = 90 * time.Second

	maxFrame = 1 << 20
)

// Run describes a process to start.
type Run struct {
	Script  string            // a PowerShell script; either this or Command
	Command string            // a command line
	User    string            // user account to run it as
	Pass    string            //
	Desktop bool              // run it elevated on the desktop of the user who is logged on, rather than in the background
	Stdin   []byte            // only for Command
	Env     map[string]string // added to the user's own environment
	Timeout time.Duration     // 0 for none
}

// Exit is how a process started with /run has ended.
type Exit struct {
	Code     int
	TimedOut bool   // it was killed because of the timeout
	Stuck    bool   // it can't be killed, as one of its requests is stuck in a driver
	Error    string // it couldn't be started
}

// Process is a process started with /spawn.
type Process struct {
	PID     int
	Running bool
	Code    int
}

// Status is the state of the guest.
type Status struct {
	Boot    string // ID that is different for each boot
	Uptime  time.Duration
	Ready   bool   // Windows has started its services and the user is logged on
	Waiting string // what we're waiting for if it's not ready
	Version string // hash of the agent's executable
}

// WriteFrame writes a frame.
func WriteFrame(w io.Writer, typ byte, payload []byte) error {
	for {
		part := payload[:min(len(payload), maxFrame)]
		payload = payload[len(part):]
		frame := binary.BigEndian.AppendUint32([]byte{typ}, uint32(len(part)))

		if _, err := w.Write(append(frame, part...)); err != nil {
			return err
		}

		if len(payload) == 0 {
			return nil
		}
	}
}

// ReadFrame reads a frame.
func ReadFrame(r io.Reader) (byte, []byte, error) {
	header := make([]byte, 5)

	if _, err := io.ReadFull(r, header); err != nil {
		return 0, nil, err
	}

	size := binary.BigEndian.Uint32(header[1:])

	if size > maxFrame {
		return 0, nil, fmt.Errorf("agent: a frame of %d bytes", size)
	}

	payload := make([]byte, size)
	_, err := io.ReadFull(r, payload)

	return header[0], payload, err
}
