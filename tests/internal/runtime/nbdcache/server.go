// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package nbdcache is an NBD server that behaves like a disk with a volatile write cache.
//
// Writes are acknowledged at once but only become durable on FLUSH (or with FUA). On a
// simulated power cut (Crash) every not-yet-durable atom (a physical sector, normally the
// encryption sector size) independently ends up with one of the versions written to it
// since the last flush, or keeps its durable content: any outcome a real disk with a
// volatile cache may legally produce. Reads see the newest data, as on a real disk.
//
// So data that the guest wrote but never flushed is really lost, unlike with a plain QEMU
// reset, and a missing or misordered flush in the stack under test shows up as corruption
// after the "power cut". QEMU connects to the server's Unix socket (blockdev driver "nbd").
package nbdcache

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"sync"
)

// Stats are the disk's counters.
type Stats struct {
	Reads          int `json:"reads"`
	Writes         int `json:"writes"`
	FUAWrites      int `json:"fua_writes"`
	Flushes        int `json:"flushes"`
	Trims          int `json:"trims"`
	WriteZeroes    int `json:"write_zeroes"`
	BytesWritten   int64
	Crashes        int `json:"crashes"`
	Refused        int `json:"refused"`
	FailedReads    int `json:"failed_reads"`
	FailedWrites   int `json:"failed_writes"`
	FailedWhileOff int
	PendingAtoms   int `json:"pending_atoms"`
	Clients        int
}

// Server is one simulated disk.
type Server struct {
	mu        sync.Mutex
	path      string
	file      *os.File // nil: stopped
	size      int64
	atom      int64
	pending   map[int64][][]byte // atom index -> versions written since the last flush, oldest first
	order     []int64            // the atoms of pending in the order of their first write; some have been stored since
	held      int64              // bytes in pending
	off       bool               // powered off by a crash
	refuse    bool               // see RefuseWrites
	badReads  []Range            // see FailReads
	badWrites []Range            // see FailWrites
	healed    map[int64]bool     // the atoms of badReads that have been written since (nil: none ever is)
	armed     *armedCrash
	stats     Stats
	err       error // the first failure of the image file
	clients   int
	listener  net.Listener
	Socket    string
}

// maxCache is the size of the disk's cache. A bigger one would only cost the host's memory: disks have less, and
// store on their own what doesn't fit.
const maxCache = 256 << 20

// Start serves image (read-write) on a Unix socket at socket; atom is the unit a power cut
// keeps or loses as a whole.
func Start(image, socket string, atom int) (*Server, error) {
	file, err := os.OpenFile(image, os.O_RDWR, 0)

	if err != nil {
		return nil, err
	}

	info, err := file.Stat()

	if err != nil {
		file.Close()

		return nil, err
	}

	_ = os.Remove(socket)
	listener, err := net.Listen("unix", socket)

	if err != nil {
		file.Close()

		return nil, err
	}

	s := &Server{
		path:     image,
		file:     file,
		size:     info.Size(),
		atom:     int64(atom),
		pending:  map[int64][][]byte{},
		listener: listener,
		Socket:   socket,
	}

	go s.accept()

	return s, nil
}

// Stop closes the socket and the image (unflushed writes are dropped).
func (s *Server) Stop() {
	s.listener.Close()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.file != nil {
		s.file.Close()

		s.file = nil
	}

	_ = os.Remove(s.Socket)
}

// Stats returns the counters.
func (s *Server) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()

	st := s.stats
	st.PendingAtoms = len(s.pending)
	st.Clients = s.clients

	return st
}

// Err returns the first error the image file gave: from then on the guest saw a broken disk,
// which says nothing about the drivers under test.
func (s *Server) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.err
}

// CopyMedium copies what the medium holds now to dst, without what only the cache does: the disk
// as it would be if its power went at this moment, and nothing of the cache were saved.
func (s *Server) CopyMedium(dst string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.copyImage(dst)
}

func (s *Server) copyImage(dst string) error {
	if out, err := exec.Command("cp", "--sparse=always", s.path, dst).CombinedOutput(); err != nil {
		return fmt.Errorf("copying %s: %w: %s", s.path, err, out)
	}

	return nil
}
