// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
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
	return &Client{up: up, base: "http://" + address, http: &http.Client{Transport: &http.Transport{
		// one connection for each request: one that is kept would be found dead only when the guest has
		// restarted and somebody uses it
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: Silence,
	}}}
}

// ErrTimeout means that a command took longer than it was given; it has been ended.
var ErrTimeout = errors.New("the command timed out")

// ErrStuck means that a command couldn't be ended.
var ErrStuck = errors.New("a process can't be ended, as a request of its doesn't")

// GoneError means that the agent doesn't answer (any more): the guest has crashed, restarted or hangs.
type GoneError struct{ Err error }

func (e *GoneError) Error() string {
	return "the guest doesn't answer: " + e.Err.Error()
}
func (e *GoneError) Unwrap() error {
	return e.Err
}

// gone makes a GoneError of a failure to communicate; why the guest went down is a better reason, if it did.
func (c *Client) gone(err error) error {
	if cause := context.Cause(c.up); cause != nil {
		err = cause
	}

	return &GoneError{err}
}

// call sends a request; an answer other than 200 is an error. The caller closes the body.
func (c *Client) call(ctx context.Context, method, path string, query url.Values, body io.Reader) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path+"?"+query.Encode(), body)

	if err != nil {
		return nil, err
	}

	resp, err := c.http.Do(req)

	if err != nil {
		return nil, c.gone(err)
	}

	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()

		text, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		err := errors.New(strings.TrimSpace(string(text)))

		if resp.StatusCode == http.StatusNotFound {
			err = fmt.Errorf("%w: %w", fs.ErrNotExist, err)
		}

		return nil, err
	}

	return resp.Body, nil
}

func (c *Client) callJSON(ctx context.Context, method, path string, query url.Values, in, out any) error {
	var body io.Reader

	if in != nil {
		b, err := json.Marshal(in)

		if err != nil {
			return err
		}

		body = bytes.NewReader(b)
	}

	r, err := c.call(ctx, method, path, query, body)

	if err != nil {
		return err
	}

	defer r.Close()

	if err := json.NewDecoder(r).Decode(out); err != nil {
		return c.gone(err)
	}

	return nil
}

// Status asks how the guest is; it has a few seconds to answer.
func (c *Client) Status() (s Status, err error) {
	ctx, cancel := context.WithTimeout(c.up, 5*time.Second)

	defer cancel()

	return s, c.callJSON(ctx, "GET", "/status", nil, nil, &s)
}

// Output is what a finished command printed, and its exit code.
type Output struct {
	Code           int
	Stdout, Stderr []byte
}

// Run runs a command to its end. A command that ran has no error, whatever its exit code.
func (c *Client) Run(r Run) (out Output, err error) {
	out.Code = -1
	b, err := json.Marshal(r)

	if err != nil {
		return out, err
	}

	ctx, cancel := context.WithCancel(c.up)

	defer cancel()

	body, err := c.call(ctx, "POST", "/run", nil, bytes.NewReader(b))

	if err != nil {
		return out, err
	}

	defer body.Close()

	silence := time.AfterFunc(Silence, cancel)

	defer silence.Stop()

	for {
		typ, payload, err := ReadFrame(body)

		if err != nil {
			if ctx.Err() != nil {
				err = fmt.Errorf("no sign of life for %s", Silence)
			}

			return out, c.gone(err)
		}

		silence.Reset(Silence)

		switch typ {
		case FrameStdout:
			out.Stdout = append(out.Stdout, payload...)
		case FrameStderr:
			out.Stderr = append(out.Stderr, payload...)
		case FrameExit:
			var x Exit

			if err := json.Unmarshal(payload, &x); err != nil {
				return out, err
			}

			out.Code = x.Code

			switch {
			case x.Stuck:
				return out, fmt.Errorf("%w (after %s)", ErrStuck, r.Timeout)
			case x.Error != "":
				return out, errors.New(x.Error)
			case x.TimedOut:
				return out, fmt.Errorf("%w (%s)", ErrTimeout, r.Timeout)
			}

			return out, nil
		}
	}
}

// PowerShell runs a script (r.Script) to its end.
func (c *Client) PowerShell(r Run) (PSResult, error) {
	out, err := c.Run(r)

	return PSResult{Code: out.Code, Stdout: strings.ToValidUTF8(string(out.Stdout), "�"),
		Stderr: cleanCLIXML(strings.ToValidUTF8(string(out.Stderr), "�"))}, err
}

// Spawn starts a process that goes on by itself.
func (c *Client) Spawn(r Run) (p Process, err error) {
	ctx, cancel := context.WithTimeout(c.up, Silence)

	defer cancel()

	return p, c.callJSON(ctx, "POST", "/spawn", nil, r, &p)
}

// Process says how a spawned process is, and waits up to limit for its end.
func (c *Client) Process(pid int, limit time.Duration) (p Process, err error) {
	for deadline := time.Now().Add(limit); ; {
		left := max(min(time.Until(deadline), 20*time.Second), 0)
		ctx, cancel := context.WithTimeout(c.up, left+Silence)
		p = Process{}
		err = c.callJSON(ctx, "GET", "/process", url.Values{"pid": {strconv.Itoa(pid)}, "wait": {strconv.FormatInt(left.Milliseconds(), 10)}}, nil, &p)

		cancel()

		if err != nil || !p.Running || !time.Now().Before(deadline) {
			return p, err
		}
	}
}

// Kill ends a spawned process and all it started.
func (c *Client) Kill(pid int) error {
	ctx, cancel := context.WithTimeout(c.up, Silence)

	defer cancel()

	var p Process

	return c.callJSON(ctx, "POST", "/kill", url.Values{"pid": {strconv.Itoa(pid)}}, nil, &p)
}

// PutFile copies a file of the host into the guest, which checks that it arrived whole.
func (c *Client) PutFile(path, dest string) error {
	f, err := os.Open(path)

	if err != nil {
		return err
	}

	defer f.Close()

	h := sha256.New()

	if _, err := io.Copy(h, f); err != nil {
		return err
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}

	r, err := c.call(c.up, "PUT", "/file", url.Values{"path": {dest}, "sha256": {hex.EncodeToString(h.Sum(nil))}}, f)

	if err != nil {
		return fmt.Errorf("copying %s to the guest: %w", filepath.Base(path), err)
	}

	return r.Close()
}

// GetFile writes a file of the guest to w; fs.ErrNotExist if there is none.
func (c *Client) GetFile(path string, w io.Writer) error {
	r, err := c.call(c.up, "GET", "/file", url.Values{"path": {path}}, nil)

	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}

	defer r.Close()

	if _, err := io.Copy(w, r); err != nil {
		return c.gone(err)
	}

	return nil
}

// PutTree replaces a folder of the guest by a copy of the host's folder root.
func (c *Client) PutTree(root, dest string) error {
	pr, pw := io.Pipe()

	go func() { pw.CloseWithError(tarTree(pw, root)) }()

	r, err := c.call(c.up, "PUT", "/tree", url.Values{"path": {dest}}, pr)

	pr.Close()

	if err != nil {
		return fmt.Errorf("copying %s to the guest: %w", root, err)
	}

	return r.Close()
}

func tarTree(w io.Writer, root string) error {
	t := tar.NewWriter(w)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		rel, err := filepath.Rel(root, p)

		if err != nil {
			return err
		}

		f, err := os.Open(p)

		if err != nil {
			return err
		}

		defer f.Close()

		st, err := f.Stat()

		if err != nil {
			return err
		}

		if err := t.WriteHeader(&tar.Header{Name: filepath.ToSlash(rel), Mode: 0o644, Size: st.Size(), Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return err
		}

		_, err = io.Copy(t, f)

		return err
	})

	if err != nil {
		return err
	}

	return t.Close()
}
