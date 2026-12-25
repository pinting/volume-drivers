// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"time"

	"volume-drivers.test/internal/runtime/agent"
)

// endLimit is how long the processes of a command that was ended may take to go away.
const endLimit = 30 * time.Second

// frameWriter sends the frames of a reply. Nothing is written any more once it is closed: a program that can't be
// ended may still have output when its request is long over.
type frameWriter struct {
	w http.ResponseWriter

	mu     sync.Mutex
	closed bool
}

func (f *frameWriter) send(kind byte, payload []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.closed {
		return
	}

	_ = agent.WriteFrame(f.w, kind, payload)
	_ = http.NewResponseController(f.w).Flush()
}

func (f *frameWriter) close() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.closed = true
}

// sendAlive sends a frame every few seconds until the context ends.
func (f *frameWriter) sendAlive(ctx context.Context) {
	ticker := time.NewTicker(agent.Heartbeat)

	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			f.send(agent.FrameAlive, nil)
		}
	}
}

// sendOutput sends what comes from a pipe until its other end is closed.
func (f *frameWriter) sendOutput(kind byte, pipe *os.File) {
	buffer := make([]byte, 64<<10)

	for {
		n, err := pipe.Read(buffer)

		if n > 0 {
			f.send(kind, buffer[:n])
		}

		if err != nil {
			return
		}
	}
}

func (s *server) run(w http.ResponseWriter, req *http.Request) {
	var r agent.Run

	if err := json.NewDecoder(req.Body).Decode(&r); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}

	frames := &frameWriter{w: w}

	defer frames.close()

	ctx, cancel := context.WithCancel(req.Context())

	defer cancel()

	// (from here on, and while the process is being started, the host hears from us)
	go frames.sendAlive(ctx)

	exit, _ := json.Marshal(s.runCommand(ctx, r, frames))

	frames.send(agent.FrameExit, exit)

	if r.Script != "" && r.User != "" {
		go s.prepareSpare(r.User, r.Pass)
	}
}

func (s *server) runCommand(ctx context.Context, r agent.Run, frames *frameWriter) agent.Exit {
	p, err := s.launch(r, true)

	if err != nil {
		return agent.Exit{Code: -1, Error: err.Error()}
	}

	defer p.close()

	var output sync.WaitGroup

	output.Go(func() { frames.sendOutput(agent.FrameStdout, p.stdout) })
	output.Go(func() { frames.sendOutput(agent.FrameStderr, p.stderr) })

	exit := p.waitForExit(ctx, r.Timeout)

	p.kill() // what it left behind, which also closes the pipes

	done := make(chan struct{})

	go func() {
		output.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(endLimit):
		exit.Stuck = true
	}

	return exit
}

// waitForExit waits until the process has ended, its time is over or the host has hung up.
func (p *process) waitForExit(ctx context.Context, timeout time.Duration) agent.Exit {
	deadline := time.Now().Add(timeout)

	for {
		if ended, code := p.wait(200); ended {
			return agent.Exit{Code: code}
		}

		if timeout > 0 && time.Now().After(deadline) {
			return agent.Exit{Code: -1, TimedOut: true}
		}

		if ctx.Err() != nil {
			return agent.Exit{Code: -1}
		}
	}
}
