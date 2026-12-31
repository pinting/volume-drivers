// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Client is a connection to the agent of a guest.
type Client struct {
	up   context.Context
	base string
	http *http.Client
}

// NewClient returns a client for the agent at address (host:port). All calls end when up does, with
// its cause as the error.
func NewClient(up context.Context, address string) *Client {
	transport := &http.Transport{
		// Use a new connection for each request. If the guest had been restarted, we would only find out
		// that an existing one is dead when trying to use it.
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: Silence,
		DialContext:           dial,
	}

	return &Client{
		up:   up,
		base: "http://" + address,
		http: &http.Client{Transport: transport},
	}
}

// The ports that we connect from, below those that Linux picks by itself. QEMU uses the same number for
// its connection to Windows, which remembers a closed connection for a few minutes. If its port is used
// again in that time after a big upload, Windows ignores the new connection for a minute or longer. So
// we go through all of them in turn.
const (
	firstPort = 12000
	numPorts  = 20000
)

var lastPort atomic.Uint32

func init() {
	lastPort.Store(rand.Uint32N(numPorts))
}

func dial(ctx context.Context, network, address string) (net.Conn, error) {
	for try := 0; ; try++ {
		dialer := net.Dialer{LocalAddr: &net.TCPAddr{Port: firstPort + int(lastPort.Add(1)%numPorts)}}
		conn, err := dialer.DialContext(ctx, network, address)

		// another program is using this port
		if try < 100 && (errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, syscall.EADDRNOTAVAIL)) {
			continue
		}

		return conn, err
	}
}

// ErrTimeout means that a command took too long and has been killed.
var ErrTimeout = errors.New("the command timed out")

// ErrStuck means that a command couldn't be killed.
var ErrStuck = errors.New("a process can't be ended, as a request of its doesn't")

// GoneError means that the agent doesn't respond, because the guest has crashed, been restarted, or
// hangs.
type GoneError struct {
	Err error
}

func (e *GoneError) Error() string {
	return "the guest doesn't answer: " + e.Err.Error()
}

func (e *GoneError) Unwrap() error {
	return e.Err
}

// wrapGone converts a communication error to a GoneError. If we know why the guest went down it
// uses that as the reason instead.
func (c *Client) wrapGone(err error) error {
	if cause := context.Cause(c.up); cause != nil {
		err = cause
	}

	return &GoneError{Err: err}
}

// send sends a request. Any status other than 200 is an error. The caller has to close the body.
func (c *Client) send(ctx context.Context, method, path string, query url.Values, body io.Reader) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path+"?"+query.Encode(), body)

	if err != nil {
		return nil, err
	}

	resp, err := c.http.Do(req)

	if err != nil {
		return nil, c.wrapGone(err)
	}

	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}

	defer resp.Body.Close()

	text, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	err = errors.New(strings.TrimSpace(string(text)))

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}

	return nil, err
}

func (c *Client) sendJSON(ctx context.Context, method, path string, query url.Values, in, out any) error {
	var body io.Reader

	if in != nil {
		data, err := json.Marshal(in)

		if err != nil {
			return err
		}

		body = bytes.NewReader(data)
	}

	answer, err := c.send(ctx, method, path, query, body)

	if err != nil {
		return err
	}

	defer answer.Close()

	if err := json.NewDecoder(answer).Decode(out); err != nil {
		return c.wrapGone(err)
	}

	return nil
}

// Status returns the state of the guest, which has a few seconds to respond.
func (c *Client) Status() (Status, error) {
	var status Status

	ctx, cancel := context.WithTimeout(c.up, 5*time.Second)

	defer cancel()

	err := c.sendJSON(ctx, "GET", "/status", nil, nil, &status)

	return status, err
}

// Output is the output and exit code of a command.
type Output struct {
	Code           int
	Stdout, Stderr []byte
}

// Run runs a command and waits for it to finish. If it was run this doesn't return an error,
// whatever the exit code.
func (c *Client) Run(r Run) (Output, error) {
	failed := Output{Code: -1}
	data, err := json.Marshal(r)

	if err != nil {
		return failed, err
	}

	ctx, cancel := context.WithCancel(c.up)

	defer cancel()

	body, err := c.send(ctx, "POST", "/run", nil, bytes.NewReader(data))

	if err != nil {
		return failed, err
	}

	defer body.Close()

	silence := time.AfterFunc(Silence, cancel)

	defer silence.Stop()

	out, exit, err := readOutput(body, func() { silence.Reset(Silence) })

	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("no sign of life for %s", Silence)
	}

	if err != nil {
		return out, c.wrapGone(err)
	}

	return out, exit.check(r.Timeout)
}

// readOutput collects the output of a command until it has ended.
func readOutput(body io.Reader, onFrame func()) (Output, Exit, error) {
	out := Output{Code: -1}

	for {
		typ, payload, err := ReadFrame(body)

		if err != nil {
			return out, Exit{}, err
		}

		onFrame()

		switch typ {
		case FrameStdout:
			out.Stdout = append(out.Stdout, payload...)
		case FrameStderr:
			out.Stderr = append(out.Stderr, payload...)
		case FrameExit:
			var exit Exit

			err := json.Unmarshal(payload, &exit)
			out.Code = exit.Code

			return out, exit, err
		}
	}
}

// check returns an error if the command didn't end by itself.
func (e Exit) check(timeout time.Duration) error {
	switch {
	case e.Stuck:
		return fmt.Errorf("%w (after %s)", ErrStuck, timeout)
	case e.Error != "":
		return errors.New(e.Error)
	case e.TimedOut:
		return fmt.Errorf("%w (%s)", ErrTimeout, timeout)
	default:
		return nil
	}
}

// PowerShell runs a script (r.Script) and waits for it to finish.
func (c *Client) PowerShell(r Run) (PSResult, error) {
	out, err := c.Run(r)
	result := PSResult{
		Code:   out.Code,
		Stdout: strings.ToValidUTF8(string(out.Stdout), "�"),
		Stderr: cleanCLIXML(strings.ToValidUTF8(string(out.Stderr), "�")),
	}

	return result, err
}

// Spawn starts a process in the background.
func (c *Client) Spawn(r Run) (Process, error) {
	var process Process

	ctx, cancel := context.WithTimeout(c.up, Silence)

	defer cancel()

	err := c.sendJSON(ctx, "POST", "/spawn", nil, r, &process)

	return process, err
}

// Process returns the state of a process started with Spawn, after waiting for up to limit for it
// to end.
func (c *Client) Process(pid int, limit time.Duration) (Process, error) {
	deadline := time.Now().Add(limit)

	for {
		left := max(min(time.Until(deadline), 20*time.Second), 0)
		process, err := c.waitProcess(pid, left)

		if err != nil || !process.Running || !time.Now().Before(deadline) {
			return process, err
		}
	}
}

func (c *Client) waitProcess(pid int, limit time.Duration) (Process, error) {
	var process Process

	ctx, cancel := context.WithTimeout(c.up, limit+Silence)

	defer cancel()

	query := url.Values{
		"pid":  {strconv.Itoa(pid)},
		"wait": {strconv.FormatInt(limit.Milliseconds(), 10)},
	}

	err := c.sendJSON(ctx, "GET", "/process", query, nil, &process)

	return process, err
}

// Kill ends a process started with Spawn and all of its children.
func (c *Client) Kill(pid int) error {
	var process Process

	ctx, cancel := context.WithTimeout(c.up, Silence)

	defer cancel()

	return c.sendJSON(ctx, "POST", "/kill", url.Values{"pid": {strconv.Itoa(pid)}}, nil, &process)
}
