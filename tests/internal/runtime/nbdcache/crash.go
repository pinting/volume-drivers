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

// armedCrash is a power cut that waits for a write request.
type armedCrash struct {
	seed uint64
	p    float64
	left int // write requests until then
	done chan CrashResult
}

// Crash cuts the power: each pending atom reaches the medium with probability p (in a
// random one of its versions), the rest are lost, and every request fails from then on.
// The cut happens just before the k-th write request that arrives after the call (k random
// in 1..1000), so it lands inside a write burst rather than in the quiet moment after a
// flush; if no write comes within 5 seconds it happens then.
func (s *Server) Crash(seed uint64, p float64) CrashResult {
	return s.CrashWithin(1000, seed, p)
}

// CrashWithin is Crash with k in 1..most, for a short burst of writes.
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

// fire cuts the power now. It returns whether a write request hasn't done so before.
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

// countDown cuts the power if a write request is the one that an armed crash waits for.
func (s *Server) countDown() {
	if s.armed == nil {
		return
	}

	s.armed.left--

	if s.armed.left > 0 {
		return
	}

	cut := s.armed
	s.armed = nil

	cut.done <- s.cutPower(cut.seed, cut.p)
}

// CopyAfterCut copies the disk to dst as a power cut at this moment might leave it (see Crash); the disk itself goes
// on.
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
	result := s.pickSurvivors(seed, p, func(atom int64, data []byte) { _ = s.store(atom, data) }) // (Err tells)

	s.clear()

	s.stats.Crashes++
	s.off = true

	return result
}

// pickSurvivors picks what of the cache reaches the medium in a power cut, and stores it.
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
