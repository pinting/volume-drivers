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
	"maps"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"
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

// CrashResult summarizes a power cut.
type CrashResult struct {
	Applied      int    // pending atoms that reached the medium (some version)
	Dropped      int    // pending atoms lost
	OlderVersion int    // applied atoms that got an older version than the last one written
	K            string // the write request the cut happened before ("idle": no write came)
}

func (r CrashResult) String() string {
	return fmt.Sprintf("{applied %d, dropped %d, older version %d, cut before write %s}", r.Applied, r.Dropped, r.OlderVersion, r.K)
}

// Server is one simulated disk.
type Server struct {
	mu      sync.Mutex
	path    string
	f       *os.File
	size    int64
	atom    int64
	pending map[int64][][]byte // atom index -> versions written since the last flush, oldest first
	order   []int64            // the atoms of pending in the order of their first write; some have been stored since
	held    int64              // bytes in pending
	off     bool               // powered off by a crash
	refuse  bool               // see RefuseWrites
	bad     []Range            // see FailReads
	badW    []Range            // see FailWrites
	healed  map[int64]bool     // the atoms of bad that have been written since
	armed   *armedCrash
	stats   Stats
	err     error // the first failure of the image file
	clients int
	ln      net.Listener
	Socket  string
}

type armedCrash struct {
	seed  uint64
	p     float64
	left  int
	done  chan CrashResult
	fired bool
}

// maxCache is the size of the disk's cache. A bigger one would only cost the host's memory: disks have less, and
// store on their own what doesn't fit.
const maxCache = 256 << 20

// Start serves image (read-write) on a Unix socket at sock; atom is the unit a power cut
// keeps or loses as a whole.
func Start(image, sock string, atom int) (*Server, error) {
	f, err := os.OpenFile(image, os.O_RDWR, 0)

	if err != nil {
		return nil, err
	}

	st, err := f.Stat()

	if err != nil {
		f.Close()

		return nil, err
	}

	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)

	if err != nil {
		f.Close()

		return nil, err
	}

	s := &Server{path: image, f: f, size: st.Size(), atom: int64(atom), pending: map[int64][][]byte{}, ln: ln, Socket: sock}

	go s.accept()

	return s, nil
}

// Stop closes the socket and the image (unflushed writes are dropped).
func (s *Server) Stop() {
	s.ln.Close()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.f != nil {
		s.f.Close()

		s.f = nil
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

// Medium copies what the medium holds now to dst, without what only the cache does: the disk
// as it would be if its power went at this moment, and nothing of the cache were saved.
func (s *Server) Medium(dst string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.copyTo(dst)
}

func (s *Server) copyTo(dst string) error {
	if out, err := exec.Command("cp", "--sparse=always", s.path, dst).CombinedOutput(); err != nil {
		return fmt.Errorf("copying %s: %w: %s", s.path, err, out)
	}

	return nil
}

// PowerOn makes the disk work again after a crash.
func (s *Server) PowerOn() {
	s.mu.Lock()

	s.off = false

	s.mu.Unlock()
}

// RefuseWrites has every write (and TRIM) fail from now on, or work again; reads and flushes go on:
// a disk that can't store anything any more.
func (s *Server) RefuseWrites(on bool) {
	s.mu.Lock()

	s.refuse = on

	s.mu.Unlock()
}

// Range is a part of the disk: the bytes from Start up to End.
type Range struct{ Start, End int64 }

// FailReads has every read of these parts of the disk fail from now on (of no part: all reads work again). What is
// written there can be read again, as on a disk that puts another sector in a bad one's place.
func (s *Server) FailReads(bad ...Range) {
	s.mu.Lock()

	s.bad, s.healed = bad, map[int64]bool{}

	s.mu.Unlock()
}

// FailWrites has every write that touches one of these parts of the disk fail from now on, and change nothing (of no
// part: all writes work again).
func (s *Server) FailWrites(bad ...Range) {
	s.mu.Lock()

	s.badW = bad

	s.mu.Unlock()
}

// Crash cuts the power: each pending atom reaches the medium with probability p (in a
// random one of its versions), the rest are lost, and every request fails from then on.
// The cut happens just before the k-th write request that arrives after the call (k random
// in 1..1000), so it lands inside a write burst rather than in the quiet moment after a
// flush; if no write comes within 5 seconds it happens then.
func (s *Server) Crash(seed uint64, p float64) CrashResult {
	r := rand.New(rand.NewPCG(seed^0x5eed, 0))
	k := 1 + r.IntN(1000)
	a := &armedCrash{seed: seed, p: p, left: k, done: make(chan CrashResult, 1)}

	s.mu.Lock()

	s.armed = a

	s.mu.Unlock()

	select {
	case res := <-a.done:
		res.K = fmt.Sprint(k)

		return res
	case <-time.After(5 * time.Second):
	}

	s.mu.Lock()

	if !a.fired {
		s.armed = nil
		a.fired = true
		res := s.crashLocked(a.seed, a.p)

		s.mu.Unlock()

		res.K = "idle"

		return res
	}

	s.mu.Unlock()

	res := <-a.done
	res.K = fmt.Sprint(k)

	return res
}

// CutCopy copies the disk to dst as a power cut at this moment might leave it (see Crash); the disk itself goes on.
func (s *Server) CutCopy(dst string, seed uint64, p float64) (CrashResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.copyTo(dst); err != nil {
		return CrashResult{}, err
	}

	f, err := os.OpenFile(dst, os.O_WRONLY, 0)

	if err != nil {
		return CrashResult{}, err
	}

	res := s.survivors(seed, p, func(atom int64, b []byte) {
		if _, werr := f.WriteAt(b, atom*s.atom); werr != nil && err == nil {
			err = werr
		}
	})

	if cerr := f.Close(); err == nil {
		err = cerr
	}

	res.K = "a copy"

	return res, err
}

func (s *Server) crashLocked(seed uint64, p float64) CrashResult {
	res := s.survivors(seed, p, func(atom int64, b []byte) { _ = s.store(atom, b) }) // (Err tells)

	s.empty()

	s.stats.Crashes++
	s.off = true

	return res
}

// survivors picks what of the cache reaches the medium in a power cut, and stores it.
func (s *Server) survivors(seed uint64, p float64, store func(atom int64, b []byte)) CrashResult {
	r := rand.New(rand.NewPCG(seed, 1))
	var res CrashResult

	for _, a := range slices.Sorted(maps.Keys(s.pending)) {
		v := s.pending[a]

		if r.Float64() < p {
			k := r.IntN(len(v))

			if k != len(v)-1 {
				res.OlderVersion++
			}

			store(a, v[k])

			res.Applied++
		} else {
			res.Dropped++
		}
	}

	return res
}
