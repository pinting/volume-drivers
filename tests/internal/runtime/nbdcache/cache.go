// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package nbdcache

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
)

// The disk's two layers: the image file is what the medium holds, pending what only its cache does.

// failed keeps the first error of the image file (the host's: its work directory is full, say),
// for Err. The guest gets it as an I/O error; without that, a write that never reached the image
// would look like one that the drivers under test lost.
func (s *Server) failed(err error) error {
	if err != nil && s.err == nil && s.f != nil { // (nil: stopped)
		s.err = fmt.Errorf("the host can't store %s: %w", s.path, err)
	}

	return err
}

// durable reads what the medium holds (zeros past the image's end).
func (s *Server) durable(off, n int64) ([]byte, error) {
	b := make([]byte, n)

	if _, err := s.f.ReadAt(b, off); err != nil && !errors.Is(err, io.EOF) {
		return nil, s.failed(err)
	}

	return b, nil
}

func (s *Server) store(atom int64, b []byte) error {
	_, err := s.f.WriteAt(b, atom*s.atom)

	return s.failed(err)
}

func newest(versions [][]byte) []byte {
	return versions[len(versions)-1]
}

// unreadable tells whether a read hits one of the bad parts (see FailReads).
func (s *Server) unreadable(off, n int64) bool {
	for _, r := range s.bad {
		for a := max(off, r.Start) / s.atom; a*s.atom < min(off+n, r.End); a++ {
			if !s.healed[a] {
				return true
			}
		}
	}

	return false
}

func (s *Server) unwritable(off, n int64) bool {
	return slices.ContainsFunc(s.badW, func(r Range) bool { return off < r.End && off+n > r.Start })
}

func (s *Server) read(off, n int64) ([]byte, error) {
	out, err := s.durable(off, n)

	if err != nil || len(s.pending) == 0 {
		return out, err
	}

	for a := off / s.atom; a <= (off+n-1)/s.atom; a++ {
		if v := s.pending[a]; len(v) > 0 {
			st := a * s.atom
			lo, hi := max(st, off), min(st+s.atom, off+n)

			copy(out[lo-off:hi-off], newest(v)[lo-st:hi-st])
		}
	}

	return out, nil
}

func (s *Server) write(off int64, data []byte, fua bool) error {
	n := int64(len(data))

	for a := off / s.atom; a <= (off+n-1)/s.atom; a++ {
		st := a * s.atom
		lo, hi := max(st, off), min(st+s.atom, off+n)
		nv := make([]byte, s.atom)

		if hi-lo < s.atom { // part of an atom: the rest stays as it is
			if v := s.pending[a]; len(v) > 0 {
				copy(nv, newest(v))
			} else if old, err := s.durable(st, s.atom); err != nil {
				return err
			} else {
				copy(nv, old)
			}
		}

		copy(nv[lo-st:hi-st], data[lo-off:hi-off])

		if len(s.bad) > 0 && hi-lo == s.atom {
			s.healed[a] = true
		}

		if fua {
			if err := s.store(a, nv); err != nil {
				return err
			}

			s.forget(a)
		} else {
			if len(s.pending[a]) == 0 {
				s.order = append(s.order, a)
			}

			s.pending[a] = append(s.pending[a], nv)
			s.held += s.atom
		}
	}

	return s.shrink()
}

// forget drops an atom from the cache.
func (s *Server) forget(a int64) {
	s.held -= int64(len(s.pending[a])) * s.atom

	delete(s.pending, a)
}

// shrink stores the atoms that have waited longest while the cache holds more than it can.
func (s *Server) shrink() error {
	for s.held > maxCache && len(s.order) > 0 {
		a := s.order[0]
		s.order = s.order[1:]

		if v := s.pending[a]; len(v) > 0 {
			if err := s.store(a, newest(v)); err != nil {
				return err
			}

			s.forget(a)
		}
	}

	return nil
}

// flush makes everything pending durable. No fsync: the image file's content *is* the
// durable state of the simulated disk (host crashes aren't simulated), and an fsync on a busy
// host can block every guest request for many seconds.
func (s *Server) flush() error {
	for _, a := range slices.Sorted(maps.Keys(s.pending)) {
		if err := s.store(a, newest(s.pending[a])); err != nil {
			return err
		}
	}

	s.empty()

	return nil
}

func (s *Server) empty() {
	s.pending, s.order, s.held = map[int64][][]byte{}, nil, 0
}
