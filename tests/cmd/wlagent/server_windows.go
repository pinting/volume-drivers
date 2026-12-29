// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"

	"golang.org/x/sys/windows"

	"volume-drivers.test/internal/runtime/agent"
)

type server struct {
	boot    string
	version string

	mu sync.Mutex
	// Processes started with /spawn. As we have handles for these, Windows doesn't reuse their PIDs.
	processes map[int]*process
	spare     *spare
}

func serve() error {
	s := &server{
		boot:      getBootID(),
		version:   hashProgram(),
		processes: map[int]*process{},
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /status", s.getStatus)
	mux.HandleFunc("POST /run", s.run)
	mux.HandleFunc("POST /spawn", s.spawn)
	mux.HandleFunc("GET /process", s.getProcess)
	mux.HandleFunc("POST /kill", s.kill)
	mux.HandleFunc("PUT /file", putFile)
	mux.HandleFunc("GET /file", getFile)
	mux.HandleFunc("PUT /tree", putTree)

	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", agent.Port))

	if err != nil {
		return err
	}

	return http.Serve(listener, mux)
}

func fail(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func reply(w http.ResponseWriter, value any) {
	_ = json.NewEncoder(w).Encode(value)
}

func (s *server) getStatus(w http.ResponseWriter, _ *http.Request) {
	waiting := findMissing()

	reply(w, agent.Status{
		Boot:    s.boot,
		Uptime:  windows.DurationSinceBoot(),
		Ready:   waiting == "",
		Waiting: waiting,
		Version: s.version,
	})
}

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

	s.addProcess(p)
	reply(w, agent.Process{PID: p.pid, Running: true})
}

func (s *server) addProcess(p *process) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.processes[p.pid] = p
}

// findProcess returns the process that a request refers to. If there's no such process it sends a
// reply and returns nil.
func (s *server) findProcess(w http.ResponseWriter, req *http.Request) *process {
	pid, _ := strconv.Atoi(req.URL.Query().Get("pid"))

	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.processes[pid]

	if p == nil {
		http.Error(w, fmt.Sprintf("process %d wasn't started here", pid), http.StatusNotFound)
	}

	return p
}

func (s *server) getProcess(w http.ResponseWriter, req *http.Request) {
	p := s.findProcess(w, req)

	if p == nil {
		return
	}

	milliseconds, _ := strconv.Atoi(req.URL.Query().Get("wait"))

	replyProcess(w, p, uint32(min(max(milliseconds, 0), 60_000)))
}

func (s *server) kill(w http.ResponseWriter, req *http.Request) {
	p := s.findProcess(w, req)

	if p == nil {
		return
	}

	p.kill()
	replyProcess(w, p, 10_000)
}

func replyProcess(w http.ResponseWriter, p *process, milliseconds uint32) {
	ended, code := p.wait(milliseconds)

	reply(w, agent.Process{PID: p.pid, Running: !ended, Code: code})
}

// launch starts a process as described by a request.
func (s *server) launch(r agent.Run, piped bool) (*process, error) {
	if r.Script != "" {
		return s.launchScript(r, piped)
	}

	who, err := findAccount(r)

	if err != nil {
		return nil, err
	}

	env, err := who.createEnv(r.Env)

	if err != nil {
		who.close()

		return nil, err
	}

	p, err := start(who, r.Command, env, r.Desktop, piped)

	if err != nil {
		return nil, err
	}

	if piped {
		go p.feed(r.Stdin)
	}

	return p, nil
}

func (s *server) launchScript(r agent.Run, piped bool) (*process, error) {
	if r.Desktop || !piped {
		return nil, errors.New("scripts run in the background, and are waited for")
	}

	p, err := s.startPowerShell(r)

	if err != nil {
		return nil, err
	}

	go p.feed(encodeScript(r.Script))

	return p, nil
}

func findAccount(r agent.Run) (*account, error) {
	if r.Desktop {
		return getDesktopUser()
	}

	return logOn(r.User, r.Pass)
}
