// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package nbdcache

func (s *Server) durable(off, n int64) []byte {
	b := make([]byte, n)
	_, _ = s.f.ReadAt(b, off) // past EOF stays zero
	return b
}

func (s *Server) read(off, n int64) []byte {
	out := s.durable(off, n)
	if len(s.pending) == 0 {
		return out
	}
	for a := off / s.atom; a <= (off+n-1)/s.atom; a++ {
		if v := s.pending[a]; len(v) > 0 {
			st := a * s.atom
			lo, hi := max(st, off), min(st+s.atom, off+n)
			copy(out[lo-off:hi-off], v[len(v)-1][lo-st:hi-st])
		}
	}
	return out
}

func (s *Server) write(off int64, data []byte, fua bool) {
	n := int64(len(data))
	for a := off / s.atom; a <= (off+n-1)/s.atom; a++ {
		st := a * s.atom
		lo, hi := max(st, off), min(st+s.atom, off+n)
		var nv []byte
		if lo == st && hi == st+s.atom {
			nv = append([]byte(nil), data[lo-off:hi-off]...)
		} else {
			if v := s.pending[a]; len(v) > 0 {
				nv = append([]byte(nil), v[len(v)-1]...)
			} else {
				nv = s.durable(st, s.atom)
			}
			copy(nv[lo-st:hi-st], data[lo-off:hi-off])
		}
		if fua {
			_, _ = s.f.WriteAt(nv, st)
			delete(s.pending, a)
		} else {
			s.pending[a] = append(s.pending[a], nv)
		}
	}
}

// flush makes everything pending durable. No fsync: the image file's content *is* the
// durable state of the simulated disk (host crashes aren't simulated), and an fsync on a busy
// host can block every guest request for many seconds.
func (s *Server) flush() {
	for a, v := range s.pending {
		_, _ = s.f.WriteAt(v[len(v)-1], a*s.atom)
	}
	s.pending = map[int64][][]byte{}
}
