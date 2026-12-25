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
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client talks to the agent of one guest.
type Client struct {
	up   context.Context
	base string
	http *http.Client
}

// NewClient returns a client for the agent at address (host:port). When up ends, so does every call: its
// cause is what the error says.
func NewClient(up context.Context, address string) *Client {
	transport := &http.Transport{
		// one connection for each request: one that is kept would be found dead only when the guest has
		// restarted and somebody uses it
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: Silence,
	}

	return &Client{
		up:   up,
		base: "http://" + address,
		http: &http.Client{Transport: transport},
	}
}

// ErrTimeout means that a command took longer than it was given; it has been ended.
var ErrTimeout = errors.New("the command timed out")

// ErrStuck means that a command couldn't be ended.
var ErrStuck = errors.New("a process can't be ended, as a request of its doesn't")

// GoneError means that the agent doesn't answer (any more): the guest has crashed, restarted or hangs.
type GoneError struct {
	Err error
}

func (e *GoneError) Error() string {
	return "the guest doesn't answer: " + e.Err.Error()
}

func (e *GoneError) Unwrap() error {
	return e.Err
}

// wrapGone makes a GoneError of a failure to communicate; why the guest went down is a better reason, if it did.
func (c *Client) wrapGone(err error) error {
	if cause := context.Cause(c.up); cause != nil {
		err = cause
	}

	return &GoneError{Err: err}
}

// send sends a request; an answer other than 200 is an error. The caller closes the body.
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

// Status asks how the guest is; it has a few seconds to answer.
func (c *Client) Status() (Status, error) {
	var status Status

	ctx, cancel := context.WithTimeout(c.up, 5*time.Second)

	defer cancel()

	err := c.sendJSON(ctx, "GET", "/status", nil, nil, &status)

	return status, err
}

// Output is what a finished command printed, and its exit code.
type Output struct {
	Code           int
	Stdout, Stderr []byte
}

// Run runs a command to its end. A command that ran has no error, whatever its exit code.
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

// readOutput collects what a command prints until it has ended.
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

// check returns an error for a command that didn't come to its own end.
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

// PowerShell runs a script (r.Script) to its end.
func (c *Client) PowerShell(r Run) (PSResult, error) {
	out, err := c.Run(r)
	result := PSResult{
		Code:   out.Code,
		Stdout: strings.ToValidUTF8(string(out.Stdout), "�"),
		Stderr: cleanCLIXML(strings.ToValidUTF8(string(out.Stderr), "�")),
	}

	return result, err
}

// Spawn starts a process that goes on by itself.
func (c *Client) Spawn(r Run) (Process, error) {
	var process Process

	ctx, cancel := context.WithTimeout(c.up, Silence)

	defer cancel()

	err := c.sendJSON(ctx, "POST", "/spawn", nil, r, &process)

	return process, err
}

// Process says how a spawned process is, and waits up to limit for its end.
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

// Kill ends a spawned process and all it started.
func (c *Client) Kill(pid int) error {
	var process Process

	ctx, cancel := context.WithTimeout(c.up, Silence)

	defer cancel()

	return c.sendJSON(ctx, "POST", "/kill", url.Values{"pid": {strconv.Itoa(pid)}}, nil, &process)
}
