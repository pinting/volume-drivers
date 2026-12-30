// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package nbdcache

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"time"
)

// CrashResult contains statistics about a power cut.
type CrashResult struct {
	Applied      int    // number of pending atoms of which some version reached the medium
	Dropped      int    // number of pending atoms that were lost
	OlderVersion int    // number of applied atoms for which this wasn't the last version written
	K            string // number of the write or flush during which the power was cut ("idle" if there wasn't one)
}

func (r CrashResult) String() string {
	return fmt.Sprintf("{applied %d, dropped %d, older version %d, cut at request %s}", r.Applied, r.Dropped, r.OlderVersion, r.K)
}

// armedCrash is a power cut that's waiting for a write or flush request.
type armedCrash struct {
	seed uint64
	p    float64
	left int // number of requests until it happens
	done chan CrashResult
}

// Crash cuts the power. Each pending atom reaches the medium with probability p, in a random one of
// its versions, and the others are lost. All further requests fail. This happens during the k-th
// write or flush request after the call, with k random from 1 to 1000. So it's in the middle of a
// burst of writes, rather than in the quiet period after a flush. If it's a write, parts of it can
// reach the medium. If there are no requests for 5 seconds it happens then.
func (s *Server) Crash(seed uint64, p float64) CrashResult {
	return s.CrashWithin(1000, seed, p)
}

// CrashWithin does the same as Crash with k from 1 to most, for short bursts of writes.
func (s *Server) CrashWithin(most int, seed uint64, p float64) CrashResult {
	r := rand.New(rand.NewPCG(seed^0x5eed, 0))
	k := 1 + r.IntN(most)
	cut := &armedCrash{
		seed: seed,
		p:    p,
		left: k,
		done: make(chan CrashResult, 1),
	}

	s.arm(cut)

	select {
	case result := <-cut.done:
		result.K = fmt.Sprint(k)

		return result
	case <-time.After(5 * time.Second):
	}

	if s.fire(cut) {
		result := <-cut.done
		result.K = "idle"

		return result
	}

	result := <-cut.done
	result.K = fmt.Sprint(k)

	return result
}

func (s *Server) arm(cut *armedCrash) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.armed = cut
}

// fire cuts the power now. It returns false if a request has already done so.
func (s *Server) fire(cut *armedCrash) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.armed != cut {
		return false
	}

	s.armed = nil

	cut.done <- s.cutPower(cut.seed, cut.p)

	return true
}

// countDown cuts the power if this is the request that an armed crash is waiting for.
func (s *Server) countDown(r request) {
	if s.armed == nil || !r.isWrite() && r.typ != cmdFlush {
		return
	}

	s.armed.left--

	if s.armed.left > 0 {
		return
	}

	cut := s.armed
	s.armed = nil

	// Even a write with FUA is only on the medium for certain when it has completed.
	if r.typ == cmdWrite && s.findFault(r) == 0 {
		_ = s.write(r.off, r.payload, false)
	}

	cut.done <- s.cutPower(cut.seed, cut.p)
}

// CopyAfterCut copies the disk to dst in the state that a power cut could leave it in, see Crash.
// The disk itself carries on.
func (s *Server) CopyAfterCut(dst string, seed uint64, p float64) (CrashResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.copyImage(dst); err != nil {
		return CrashResult{}, err
	}

	file, err := os.OpenFile(dst, os.O_WRONLY, 0)

	if err != nil {
		return CrashResult{}, err
	}

	var failures []error

	result := s.pickSurvivors(seed, p, func(atom int64, data []byte) {
		_, err := file.WriteAt(data, atom*s.atom)
		failures = append(failures, err)
	})

	result.K = "a copy"
	failures = append(failures, file.Close())

	return result, errors.Join(failures...)
}

func (s *Server) cutPower(seed uint64, p float64) CrashResult {
	// errors get returned by Err
	result := s.pickSurvivors(seed, p, func(atom int64, data []byte) { _ = s.store(atom, data) })

	s.clear()

	s.stats.Crashes++
	s.off = true

	return result
}

// pickSurvivors chooses which parts of the cache reach the medium in a power cut, and stores them.
func (s *Server) pickSurvivors(seed uint64, p float64, store func(atom int64, data []byte)) CrashResult {
	var result CrashResult

	r := rand.New(rand.NewPCG(seed, 1))

	for _, atom := range slices.Sorted(maps.Keys(s.pending)) {
		if r.Float64() >= p {
			result.Dropped++

			continue
		}

		versions := s.pending[atom]
		chosen := r.IntN(len(versions))

		if chosen != len(versions)-1 {
			result.OlderVersion++
		}

		store(atom, versions[chosen])

		result.Applied++
	}

	return result
}

// CrashAt does the same as Crash, during exactly the k-th request after the call.
func (s *Server) CrashAt(k int, seed uint64, p float64) CrashResult {
	cut := &armedCrash{seed: seed, p: p, left: k, done: make(chan CrashResult, 1)}

	s.arm(cut)

	select {
	case result := <-cut.done:
		result.K = fmt.Sprint(k)

		return result
	case <-time.After(8 * time.Second):
	}

	idle := s.fire(cut)
	result := <-cut.done
	result.K = fmt.Sprint(k)

	if idle {
		result.K = "idle"
	}

	return result
}
