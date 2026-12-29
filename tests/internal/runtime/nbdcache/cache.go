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

// The simulated disk consists of the image file, which is what's on the medium, and pending, which
// is only in the disk's cache.

// keepError records the first error for the image file, to be returned by Err. This is a problem on
// the host, for instance that the work directory is full. The guest gets it as an I/O error. If we
// didn't record it, a write that never reached the image would look as if the drivers had lost it.
func (s *Server) keepError(err error) error {
	if err != nil && s.err == nil && s.file != nil { // nil after it has been stopped
		s.err = fmt.Errorf("the host can't store %s: %w", s.path, err)
	}

	return err
}

// readMedium reads from the medium, with zeroes beyond the end of the image.
func (s *Server) readMedium(off, n int64) ([]byte, error) {
	b := make([]byte, n)

	if _, err := s.file.ReadAt(b, off); err != nil && !errors.Is(err, io.EOF) {
		return nil, s.keepError(err)
	}

	return b, nil
}

func (s *Server) store(atom int64, b []byte) error {
	_, err := s.file.WriteAt(b, atom*s.atom)

	return s.keepError(err)
}

func newest(versions [][]byte) []byte {
	return versions[len(versions)-1]
}

func (s *Server) read(off, n int64) ([]byte, error) {
	out, err := s.readMedium(off, n)

	if err != nil || len(s.pending) == 0 {
		return out, err
	}

	for atom := off / s.atom; atom <= (off+n-1)/s.atom; atom++ {
		versions := s.pending[atom]

		if len(versions) == 0 {
			continue
		}

		start := atom * s.atom
		low, high := max(start, off), min(start+s.atom, off+n)

		copy(out[low-off:high-off], newest(versions)[low-start:high-start])
	}

	return out, nil
}

func (s *Server) write(off int64, data []byte, fua bool) error {
	n := int64(len(data))

	for atom := off / s.atom; atom <= (off+n-1)/s.atom; atom++ {
		start := atom * s.atom
		low, high := max(start, off), min(start+s.atom, off+n)
		whole := high-low == s.atom
		version, err := s.createVersion(atom, whole)

		if err != nil {
			return err
		}

		copy(version[low-start:high-start], data[low-off:high-off])

		if whole && s.healed != nil {
			s.healed[atom] = true
		}

		if err := s.keep(atom, version, fua); err != nil {
			return err
		}
	}

	return s.storeOldest()
}

// createVersion returns the buffer for a new version of an atom. If only part of it gets written,
// the rest is the same as before.
func (s *Server) createVersion(atom int64, whole bool) ([]byte, error) {
	if whole {
		return make([]byte, s.atom), nil
	}

	if versions := s.pending[atom]; len(versions) > 0 {
		return slices.Clone(newest(versions)), nil
	}

	return s.readMedium(atom*s.atom, s.atom)
}

// keep adds a version to the cache, or writes it to the medium if FUA is set.
func (s *Server) keep(atom int64, version []byte, fua bool) error {
	if fua {
		if err := s.store(atom, version); err != nil {
			return err
		}

		s.forget(atom)

		return nil
	}

	if len(s.pending[atom]) == 0 {
		s.order = append(s.order, atom)
	}

	s.pending[atom] = append(s.pending[atom], version)
	s.held += s.atom

	return nil
}

// forget removes an atom from the cache.
func (s *Server) forget(atom int64) {
	s.held -= int64(len(s.pending[atom])) * s.atom

	delete(s.pending, atom)
}

// storeOldest writes the oldest atoms to the medium until the cache is no longer over its limit.
func (s *Server) storeOldest() error {
	for s.held > maxCache && len(s.order) > 0 {
		atom := s.order[0]
		s.order = s.order[1:]
		versions := s.pending[atom]

		if len(versions) == 0 {
			continue
		}

		if err := s.store(atom, newest(versions)); err != nil {
			return err
		}

		s.forget(atom)
	}

	return nil
}

// flush writes everything in the cache to the medium. We don't call fsync, as the contents of the
// image file are the permanent state of the simulated disk. We're not simulating crashes of the
// host, and on a busy one an fsync can block every request from the guest for many seconds.
func (s *Server) flush() error {
	for _, a := range slices.Sorted(maps.Keys(s.pending)) {
		if err := s.store(a, newest(s.pending[a])); err != nil {
			return err
		}
	}

	s.clear()

	return nil
}

func (s *Server) clear() {
	s.pending = map[int64][][]byte{}
	s.order = nil
	s.held = 0
}
