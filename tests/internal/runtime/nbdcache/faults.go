// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package nbdcache

import (
	"slices"
)

// Range is a part of the disk, from Start up to but not including End.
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

// RefuseWrites makes all writes and TRIMs fail, or work again. Reads and flushes keep working. This
// is a disk that can no longer store anything.
func (s *Server) RefuseWrites(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.refuse = on
}

// FailReads makes all reads of these parts of the disk fail, or makes them work again if there are
// none. If a part gets written it can be read again, as on a disk that replaces a bad sector with
// another one.
func (s *Server) FailReads(bad ...Range) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.badReads = bad
	s.healed = map[int64]bool{}
}

// FailReadsForGood does the same as FailReads, but writing to a part doesn't make it readable
// again.
func (s *Server) FailReadsForGood(bad ...Range) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.badReads = bad
	s.healed = nil
}

// FailWrites makes all writes to these parts of the disk fail without changing anything, or makes
// them work again if there are none.
func (s *Server) FailWrites(bad ...Range) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.badWrites = bad
}

// isUnreadable returns whether a read includes one of the bad parts, see FailReads.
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

// findFault returns the error for a request that fails regardless of the disk's contents, or 0.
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
	// QEMU turns eIO into an aborted command, which Windows repeats for 30 seconds
	case (r.typ == cmdWrite || r.typ == cmdWriteZeroes) && s.isUnwritable(r.off, r.n):
		s.stats.FailedWrites++

		return eInval
	case r.typ == cmdRead && s.isUnreadable(r.off, r.n):
		s.stats.FailedReads++

		return eInval
	}

	return 0
}
