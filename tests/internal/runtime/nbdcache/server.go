// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package nbdcache is an NBD server that simulates a disk with a volatile write cache.
//
// Writes are acknowledged immediately, but only become durable after a FLUSH, or if they use FUA.
// Crash simulates a power cut. Each atom that isn't durable yet ends up with either one of the
// versions written since the last flush or its previous durable contents, independently of the
// others. An atom is a physical sector, which is normally the size of the encryption sector. This
// covers any result that would be allowed for a real disk with a volatile cache. Reads always
// return the latest data, as they do on a real disk.
//
// If the guest has written data without flushing it, it really does get lost, unlike when just
// resetting QEMU. So a missing flush, or one in the wrong place, shows up as corruption after the
// power cut. QEMU connects to the server's Unix socket (blockdev driver "nbd").
package nbdcache

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Stats contains the disk's counters.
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

// Server is a simulated disk.
type Server struct {
	mu      sync.Mutex
	path    string
	file    *os.File // nil if it's stopped
	size    int64
	atom    int64
	pending map[int64][][]byte // maps the index of an atom to the versions written since the last flush, oldest first
	// atoms in the order in which they were first written, which can include some that are no longer
	// in pending
	order     []int64
	held      int64   // size of pending in bytes
	off       bool    // powered off by a crash
	refuse    bool    // see RefuseWrites
	badReads  []Range // see FailReads
	badWrites []Range // see FailWrites
	// atoms within badReads that have been written since, or nil if this doesn't make them readable
	healed   map[int64]bool
	armed    *armedCrash
	stats    Stats
	err      error // first error for the image file
	clients  int
	listener net.Listener
	Socket   string

	flushTime time.Duration // see SetFlushTime
	flushEnd  time.Time     // when the last flush so far will be done
}

// maxCache is the size of the disk's cache. A larger one would only waste the host's memory. Real
// disks have less than this, and write anything that doesn't fit.
const maxCache = 256 << 20

// Start serves an image (read-write) on a Unix socket. atom is the unit that a power cut either
// keeps or loses completely.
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

// Stop closes the socket and the image. Any writes that haven't been flushed are lost.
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

// SetFlushTime makes each flush take this long, like on a real SSD. Other requests carry on in the
// meantime. Flushes that arrive while one is running are done together after it.
func (s *Server) SetFlushTime(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.flushTime = d
}

// getFlushDelay returns how long a flush that has just arrived takes.
func (s *Server) getFlushDelay() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.flushTime == 0 {
		return 0
	}

	now := time.Now()

	switch {
	case !now.Before(s.flushEnd): // no flush is running
		s.flushEnd = now.Add(s.flushTime)
	case !now.Before(s.flushEnd.Add(-s.flushTime)): // the last one is running already, so it's too late to join
		s.flushEnd = s.flushEnd.Add(s.flushTime)
	}

	return s.flushEnd.Sub(now)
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

// Err returns the first error for the image file. After this the guest was using a broken disk, so
// its results say nothing about the drivers.
func (s *Server) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.err
}

// CopyMedium copies the current contents of the medium to dst. This leaves out what's only in the
// cache, i.e. it's the state after a power cut in which all of that is lost.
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
