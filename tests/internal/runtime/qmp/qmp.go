// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package qmp is a client for the QEMU Machine Protocol. This uses lines of JSON on a Unix socket,
// which are replies to commands with events in between. QEMU only serves one client at a time on
// each socket.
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

// Args contains the arguments of a command.
type Args = map[string]any

// Error is an error returned by QEMU for a command.
type Error struct {
	Command string
	Class   string
	Desc    string
}

func (e *Error) Error() string {
	return fmt.Sprintf("QMP %s failed: %s: %s", e.Command, e.Class, e.Desc)
}

// ErrHung means that QEMU didn't reply in time, because its main loop is blocked.
var ErrHung = errors.New("QEMU doesn't answer")

// ErrClosed means that the connection has been closed, usually because QEMU has exited.
var ErrClosed = errors.New("QEMU has closed the connection")

// Event is a notification sent by QEMU.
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

// Conn is a QMP session. Its methods can be called from several goroutines.
type Conn struct {
	conn    net.Conn
	command sync.Mutex // held while executing a command, as there can only be one at a time
	replies chan message
	closed  chan struct{}
	hung    atomic.Bool
}

// Dial connects to QEMU. If onEvent isn't nil it's called for each event, one at a time.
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
	case <-time.After(30 * time.Second): // QEMU is either hung or serving another client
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

// Closed returns a channel that's closed when the session has ended.
func (q *Conn) Closed() <-chan struct{} {
	return q.closed
}

// Hung returns whether the session ended because QEMU didn't reply in time. The process might still
// exist.
func (q *Conn) Hung() bool {
	return q.hung.Load()
}

// Cmd executes a command and returns the "return" value as raw JSON.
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

	if name == "dump-guest-memory" { // this writes all of the guest's memory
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
		q.conn.Close() // otherwise a late reply would be mistaken for that of the next command

		return nil, fmt.Errorf("QMP %s: %w", name, ErrHung)
	}
}

// Call executes a command and decodes its result into out if this isn't nil.
func (q *Conn) Call(name string, args Args, out any) error {
	r, err := q.Cmd(name, args)

	if err != nil || out == nil {
		return err
	}

	return json.Unmarshal(r, out)
}
