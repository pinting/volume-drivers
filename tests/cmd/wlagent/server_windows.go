// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"volume-drivers.test/internal/runtime/agent"
)

type server struct {
	boot, version string

	mu        sync.Mutex
	processes map[int]*process // started with /spawn; their handles keep Windows from giving the PIDs to others
	spare     *spare
}

func fail(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func reply(w http.ResponseWriter, v any) {
	_ = json.NewEncoder(w).Encode(v)
}

func (s *server) status(w http.ResponseWriter, _ *http.Request) {
	waiting := notReady()

	reply(w, agent.Status{Boot: s.boot, Uptime: windows.DurationSinceBoot(), Ready: waiting == "", Waiting: waiting, Version: s.version})
}

// notReady says what of Windows' start the tests still have to wait for.
func notReady() string {
	m, err := mgr.Connect()

	if err != nil {
		return "the service manager"
	}

	defer m.Disconnect()

	for _, name := range []string{"Winmgmt", "PlugPlay", "LanmanServer"} {
		x, err := m.OpenService(name)

		if err != nil {
			return "the service " + name
		}

		q, err := x.Query()

		x.Close()

		if err != nil || q.State != svc.Running {
			return "the service " + name
		}
	}

	who, err := desktopUser()

	if err != nil {
		return "the user to be logged on"
	}

	defer who.close()

	if u, err := who.token.GetTokenUser(); err != nil {
		return "the user's name"
	} else if name, _, _, err := u.User.Sid.LookupAccount(""); err != nil || name == "defaultuser0" {
		return "Windows Setup" // (that's its user)
	}

	return ""
}

// spare is a PowerShell that has started already and waits for its script: that takes most of the time of a
// short one. Each is used once.
type spare struct {
	p          *process
	user, pass string
	env        []string
}

// powerShell returns a PowerShell for a script of r, which the caller writes to its input.
func (s *server) powerShell(r agent.Run) (*process, error) {
	who, err := logOn(r.User, r.Pass)

	if err != nil {
		return nil, err
	}

	env, err := who.environment(r.Env)

	if err != nil {
		who.close()

		return nil, err
	}

	s.mu.Lock()

	sp := s.spare
	s.spare = nil

	s.mu.Unlock()

	if sp != nil {
		// (an installer may have changed the PATH since it was started)
		if ended, _ := sp.p.wait(0); !ended && sp.user == r.User && sp.pass == r.Pass && slices.Equal(sp.env, env) {
			who.close()

			return sp.p, nil
		}

		sp.p.kill()
		sp.p.close()
	}

	return start(who, ps, env, false, true)
}

func (s *server) prepareSpare(user, pass string) {
	who, err := logOn(user, pass)

	if err != nil {
		return
	}

	env, err := who.environment(nil)

	if err != nil {
		who.close()

		return
	}

	p, err := start(who, ps, env, false, true)

	if err != nil {
		return
	}

	s.mu.Lock()

	if s.spare == nil {
		s.spare, p = &spare{p, user, pass, env}, nil
	}

	s.mu.Unlock()

	if p != nil {
		p.kill()
		p.close()
	}
}

func (s *server) launch(r agent.Run, piped bool) (*process, error) {
	if r.Script != "" {
		if r.Desktop || !piped {
			return nil, errors.New("scripts run in the background, and are waited for")
		}

		r.Stdin = psInput(r.Script)
		p, err := s.powerShell(r)

		if err == nil {
			go p.feed(r.Stdin)
		}

		return p, err
	}

	var who *account
	var err error

	if r.Desktop {
		who, err = desktopUser()
	} else {
		who, err = logOn(r.User, r.Pass)
	}

	if err != nil {
		return nil, err
	}

	env, err := who.environment(r.Env)

	if err != nil {
		who.close()

		return nil, err
	}

	p, err := start(who, r.Command, env, r.Desktop, piped)

	if err == nil && piped {
		go p.feed(r.Stdin)
	}

	return p, err
}

func (p *process) feed(b []byte) {
	_, _ = p.stdin.Write(b)

	p.stdin.Close()
}

func (s *server) run(w http.ResponseWriter, req *http.Request) {
	var r agent.Run

	if err := json.NewDecoder(req.Body).Decode(&r); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}

	var mu sync.Mutex
	frame := func(typ byte, b []byte) {
		mu.Lock()
		defer mu.Unlock()

		_ = agent.WriteFrame(w, typ, b)
		_ = http.NewResponseController(w).Flush()
	}

	exit := func(x agent.Exit) {
		b, _ := json.Marshal(x)

		frame(agent.FrameExit, b)
	}

	// (from here on, and while the process is being started, the host hears from us)
	stop := make(chan struct{})

	defer close(stop)

	go func() {
		t := time.NewTicker(agent.Heartbeat)

		defer t.Stop()

		for {
			select {
			case <-stop:
				return
			case <-t.C:
				mu.Lock()

				select {
				case <-stop:
				default:
					_ = agent.WriteFrame(w, agent.FrameAlive, nil)
					_ = http.NewResponseController(w).Flush()
				}

				mu.Unlock()
			}
		}
	}()

	p, err := s.launch(r, true)

	if err != nil {
		exit(agent.Exit{Code: -1, Error: err.Error()})

		return
	}

	defer p.close()

	var output sync.WaitGroup

	for f, typ := range map[*os.File]byte{p.stdout: agent.FrameStdout, p.stderr: agent.FrameStderr} {
		output.Go(func() {
			b := make([]byte, 64<<10)

			for {
				n, err := f.Read(b)

				if n > 0 {
					frame(typ, b[:n])
				}

				if err != nil {
					return
				}
			}
		})
	}

	x := agent.Exit{Code: -1}
	deadline := time.Now().Add(r.Timeout)

	for {
		var ended bool

		if ended, x.Code = p.wait(200); ended {
			break
		}

		x.TimedOut = r.Timeout > 0 && time.Now().After(deadline)

		if x.TimedOut || req.Context().Err() != nil { // (the host has hung up)
			x.Code = -1

			break
		}
	}

	p.kill() // what it left behind, which also closes the pipes

	done := make(chan struct{})

	go func() { output.Wait(); close(done) }()

	select {
	case <-done:
	case <-time.After(endLimit):
		x.Stuck = true
	}

	exit(x)

	if r.Script != "" && r.User != "" {
		go s.prepareSpare(r.User, r.Pass)
	}
}

// endLimit is how long the processes of a command that was ended may take to go away.
const endLimit = 30 * time.Second

func (s *server) spawn(w http.ResponseWriter, req *http.Request) {
	var r agent.Run

	if err := json.NewDecoder(req.Body).Decode(&r); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}

	p, err := s.launch(r, false)

	if err != nil {
		fail(w, err)

		return
	}

	s.mu.Lock()

	s.processes[p.pid] = p

	s.mu.Unlock()
	reply(w, agent.Process{PID: p.pid, Running: true})
}

func (s *server) spawned(w http.ResponseWriter, req *http.Request) *process {
	pid, _ := strconv.Atoi(req.URL.Query().Get("pid"))

	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.processes[pid]

	if p == nil {
		http.Error(w, fmt.Sprintf("process %d wasn't started here", pid), http.StatusNotFound)
	}

	return p
}

func (s *server) process(w http.ResponseWriter, req *http.Request) {
	p := s.spawned(w, req)

	if p == nil {
		return
	}

	ms, _ := strconv.Atoi(req.URL.Query().Get("wait"))
	ended, code := p.wait(uint32(min(max(ms, 0), 60_000)))

	reply(w, agent.Process{PID: p.pid, Running: !ended, Code: code})
}

func (s *server) kill(w http.ResponseWriter, req *http.Request) {
	if p := s.spawned(w, req); p != nil {
		p.kill()

		ended, code := p.wait(10_000)

		reply(w, agent.Process{PID: p.pid, Running: !ended, Code: code})
	}
}

func (s *server) putFile(w http.ResponseWriter, req *http.Request) {
	path := req.URL.Query().Get("path")

	if err := receive(req.Body, path, req.URL.Query().Get("sha256")); err != nil {
		fail(w, err)
	}
}

func receive(r io.Reader, path, want string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	part := path + ".part"
	f, err := os.Create(part)

	if err != nil {
		return err
	}

	defer os.Remove(part)

	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), r)

	if cerr := f.Close(); err == nil {
		err = cerr
	}

	if err != nil {
		return err
	}

	if got := hex.EncodeToString(h.Sum(nil)); want != "" && got != want {
		return fmt.Errorf("%s arrived damaged: %s instead of %s", path, got, want)
	}

	return os.Rename(part, path)
}

func (s *server) getFile(w http.ResponseWriter, req *http.Request) {
	path, err := windows.UTF16PtrFromString(req.URL.Query().Get("path"))

	if err != nil {
		fail(w, err)

		return
	}

	// (sharing everything: also a file that a program still writes, or that is to be deleted)
	h, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)

	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		http.Error(w, err.Error(), http.StatusNotFound)

		return
	}

	if err != nil {
		fail(w, err)

		return
	}

	f := os.NewFile(uintptr(h), "")

	defer f.Close()

	_, _ = io.Copy(w, f)
}

func (s *server) putTree(w http.ResponseWriter, req *http.Request) {
	root := req.URL.Query().Get("path")

	if err := untar(req.Body, root); err != nil {
		fail(w, err)
	}
}

func untar(r io.Reader, root string) error {
	if err := os.RemoveAll(root); err != nil {
		return err
	}

	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}

	for t := tar.NewReader(r); ; {
		h, err := t.Next()

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}

		if !filepath.IsLocal(h.Name) || h.Typeflag != tar.TypeReg {
			return fmt.Errorf("%q isn't a file of the folder", h.Name)
		}

		// (\\?\: names as they are, of any length)
		p := `\\?\` + root + `\` + strings.ReplaceAll(h.Name, "/", `\`)

		if err := os.MkdirAll(p[:strings.LastIndexByte(p, '\\')], 0o755); err != nil {
			return err
		}

		f, err := os.Create(p)

		if err != nil {
			return err
		}

		_, err = io.Copy(f, t)

		if cerr := f.Close(); err == nil {
			err = cerr
		}

		if err != nil {
			return err
		}
	}
}
