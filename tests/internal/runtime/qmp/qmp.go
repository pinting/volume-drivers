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
	c       net.Conn
	cmd     sync.Mutex // one command at a time
	replies chan message
	closed  chan struct{}
}

// Dial connects; events go to onEvent (may be nil), one after the other.
func Dial(path string, onEvent func(Event)) (*Conn, error) {
	c, err := net.DialTimeout("unix", path, 10*time.Second)

	if err != nil {
		return nil, err
	}

	q := &Conn{c: c, replies: make(chan message, 1), closed: make(chan struct{})}
	greeted := make(chan struct{})

	go q.read(onEvent, greeted)

	select {
	case <-greeted:
	case <-q.closed:
		return nil, ErrClosed
	case <-time.After(30 * time.Second): // (hung, or serving another client)
		c.Close()

		return nil, ErrHung
	}

	if _, err := q.Cmd("qmp_capabilities", nil); err != nil {
		c.Close()

		return nil, err
	}

	return q, nil
}

func (q *Conn) read(onEvent func(Event), greeted chan struct{}) {
	defer close(q.closed)

	r := bufio.NewReaderSize(q.c, 64<<10)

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
	return q.c.Close()
}

// Closed is closed when the session has ended.
func (q *Conn) Closed() <-chan struct{} {
	return q.closed
}

// Cmd runs one command and returns its "return" value (raw JSON).
func (q *Conn) Cmd(name string, args Args) (json.RawMessage, error) {
	q.cmd.Lock()
	defer q.cmd.Unlock()

	msg := map[string]any{"execute": name}

	if args != nil {
		msg["arguments"] = args
	}

	b, err := json.Marshal(msg)

	if err != nil {
		return nil, err
	}

	limit := time.Minute

	if name == "dump-guest-memory" { // (all of the guest's memory)
		limit = 15 * time.Minute
	}

	_ = q.c.SetWriteDeadline(time.Now().Add(limit))

	if _, err := q.c.Write(append(b, '\n')); err != nil {
		return nil, fmt.Errorf("QMP %s: %w", name, ErrClosed)
	}

	select {
	case m := <-q.replies:
		if m.Error != nil {
			return nil, &Error{Command: name, Class: m.Error.Class, Desc: m.Error.Desc}
		}

		return m.Return, nil
	case <-q.closed:
		return nil, fmt.Errorf("QMP %s: %w", name, ErrClosed)
	case <-time.After(limit):
		q.c.Close() // a late answer would be taken for the next command's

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
