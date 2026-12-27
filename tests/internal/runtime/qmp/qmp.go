// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package qmp is a client for QEMU's machine protocol: JSON lines on a Unix socket, answers to commands and,
// in between, events. QEMU serves one client at a time on each socket.
package qmp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Args are a command's arguments.
type Args = map[string]any

// Error is an error QEMU returned for a command.
type Error struct {
	Command string
	Class   string
	Desc    string
}

func (e *Error) Error() string {
	return fmt.Sprintf("QMP %s failed: %s: %s", e.Command, e.Class, e.Desc)
}

// ErrHung means that QEMU didn't answer in time: its main loop is blocked.
var ErrHung = errors.New("QEMU doesn't answer")

// ErrClosed means that the connection has ended, normally because QEMU has.
var ErrClosed = errors.New("QEMU has closed the connection")

// Event is something that QEMU tells of itself.
type Event struct {
	Name string
	Data json.RawMessage
	At   time.Time
}

type message struct {
	Event  string          `json:"event"`
	Data   json.RawMessage `json:"data"`
	Return json.RawMessage `json:"return"`
	Error  *struct {
		Class string `json:"class"`
		Desc  string `json:"desc"`
	} `json:"error"`
	QMP json.RawMessage `json:"QMP"`
}

// Conn is one QMP session. Its methods may be called from several goroutines.
type Conn struct {
	conn    net.Conn
	command sync.Mutex // one command at a time
	replies chan message
	closed  chan struct{}
	hung    atomic.Bool
}

// Dial connects; events go to onEvent (may be nil), one after the other.
func Dial(path string, onEvent func(Event)) (*Conn, error) {
	conn, err := net.DialTimeout("unix", path, 10*time.Second)

	if err != nil {
		return nil, err
	}

	q := &Conn{
		conn:    conn,
		replies: make(chan message, 1),
		closed:  make(chan struct{}),
	}

	if err := q.start(onEvent); err != nil {
		conn.Close()

		return nil, err
	}

	return q, nil
}

func (q *Conn) start(onEvent func(Event)) error {
	greeted := make(chan struct{})

	go q.read(onEvent, greeted)

	select {
	case <-greeted:
	case <-q.closed:
		return ErrClosed
	case <-time.After(30 * time.Second): // (hung, or serving another client)
		return ErrHung
	}

	_, err := q.Cmd("qmp_capabilities", nil)

	return err
}

func (q *Conn) read(onEvent func(Event), greeted chan struct{}) {
	defer close(q.closed)

	r := bufio.NewReaderSize(q.conn, 64<<10)

	for {
		line, err := r.ReadBytes('\n')

		if err != nil {
			return
		}

		var m message

		if json.Unmarshal(line, &m) != nil {
			continue
		}

		switch {
		case m.QMP != nil:
			close(greeted)
		case m.Event != "":
			if onEvent != nil {
				onEvent(Event{Name: m.Event, Data: m.Data, At: time.Now()})
			}
		default:
			q.replies <- m
		}
	}
}

// Close ends the session.
func (q *Conn) Close() error {
	return q.conn.Close()
}

// Closed is closed when the session has ended.
func (q *Conn) Closed() <-chan struct{} {
	return q.closed
}

// Hung says whether the session has ended because QEMU didn't answer in time. (Its process may be there still.)
func (q *Conn) Hung() bool {
	return q.hung.Load()
}

// Cmd runs one command and returns its "return" value (raw JSON).
func (q *Conn) Cmd(name string, args Args) (json.RawMessage, error) {
	q.command.Lock()
	defer q.command.Unlock()

	request := map[string]any{"execute": name}

	if args != nil {
		request["arguments"] = args
	}

	data, err := json.Marshal(request)

	if err != nil {
		return nil, err
	}

	limit := time.Minute

	if name == "dump-guest-memory" { // (all of the guest's memory)
		limit = 3 * time.Minute
	}

	_ = q.conn.SetWriteDeadline(time.Now().Add(limit))

	if _, err := q.conn.Write(append(data, '\n')); err != nil {
		return nil, fmt.Errorf("QMP %s: %w", name, ErrClosed)
	}

	return q.waitReply(name, limit)
}

func (q *Conn) waitReply(name string, limit time.Duration) (json.RawMessage, error) {
	select {
	case reply := <-q.replies:
		if reply.Error != nil {
			return nil, &Error{Command: name, Class: reply.Error.Class, Desc: reply.Error.Desc}
		}

		return reply.Return, nil
	case <-q.closed:
		return nil, fmt.Errorf("QMP %s: %w", name, ErrClosed)
	case <-time.After(limit):
		q.hung.Store(true)
		q.conn.Close() // a late answer would be taken for the next command's

		return nil, fmt.Errorf("QMP %s: %w", name, ErrHung)
	}
}

// Call runs one command and decodes its result into out (may be nil).
func (q *Conn) Call(name string, args Args, out any) error {
	r, err := q.Cmd(name, args)

	if err != nil || out == nil {
		return err
	}

	return json.Unmarshal(r, out)
}
