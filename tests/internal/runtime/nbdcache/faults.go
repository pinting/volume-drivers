// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package nbdcache

import (
	"slices"
)

// Range is a part of the disk: the bytes from Start up to End.
type Range struct {
	Start int64
	End   int64
}

// PowerOn makes the disk work again after a crash.
func (s *Server) PowerOn() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.off = false
}

// RefuseWrites has every write (and TRIM) fail from now on, or work again; reads and flushes go on:
// a disk that can't store anything any more.
func (s *Server) RefuseWrites(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.refuse = on
}

// FailReads has every read of these parts of the disk fail from now on (of no part: all reads work again). What is
// written there can be read again, as on a disk that puts another sector in a bad one's place.
func (s *Server) FailReads(bad ...Range) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.badReads = bad
	s.healed = map[int64]bool{}
}

// FailReadsForGood is FailReads for a disk that can't be helped: what is written there can't be read either.
func (s *Server) FailReadsForGood(bad ...Range) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.badReads = bad
	s.healed = nil
}

// FailWrites has every write that touches one of these parts of the disk fail from now on, and change nothing (of no
// part: all writes work again).
func (s *Server) FailWrites(bad ...Range) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.badWrites = bad
}

// isUnreadable tells whether a read hits one of the bad parts (see FailReads).
func (s *Server) isUnreadable(off, n int64) bool {
	for _, r := range s.badReads {
		for a := max(off, r.Start) / s.atom; a*s.atom < min(off+n, r.End); a++ {
			if !s.healed[a] {
				return true
			}
		}
	}

	return false
}

func (s *Server) isUnwritable(off, n int64) bool {
	return slices.ContainsFunc(s.badWrites, func(r Range) bool { return off < r.End && off+n > r.Start })
}

// findFault is the error a request gets before the disk's contents matter, or 0.
func (s *Server) findFault(r request) uint32 {
	switch {
	case s.off:
		s.stats.FailedWhileOff++

		return eIO
	case s.refuse && r.isWrite():
		s.stats.Refused++

		return eIO
	case (r.typ == cmdRead || r.isWrite()) && r.off+r.n > s.size:
		if r.typ == cmdWrite {
			return eNoSpc
		}

		return eInval
	// (QEMU makes an aborted command of eIO, which Windows tries again for 30 seconds)
	case (r.typ == cmdWrite || r.typ == cmdWriteZeroes) && s.isUnwritable(r.off, r.n):
		s.stats.FailedWrites++

		return eInval
	case r.typ == cmdRead && s.isUnreadable(r.off, r.n):
		s.stats.FailedReads++

		return eInval
	}

	return 0
}
