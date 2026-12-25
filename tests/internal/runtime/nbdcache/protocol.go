// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package nbdcache

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"syscall"
)

const (
	nbdMagic         = 0x4e42444d41474943 // "NBDMAGIC"
	ihaveopt         = 0x49484156454F5054
	optReplyMagic    = 0x3e889045565a9
	reqMagic         = 0x25609513
	simpleReplyMagic = 0x67446698

	optExportName, optAbort, optList, optInfo, optGo = 1, 2, 3, 6, 7
	repAck, repServer, repInfo                       = 1, 2, 3
	repErrUnsup                                      = 1<<31 + 1
	infoExport, infoBlockSize                        = 0, 3

	cmdRead, cmdWrite, cmdDisc, cmdFlush, cmdTrim, cmdWriteZeroes = 0, 1, 2, 3, 4, 6
	cmdFlagFUA                                                    = 1
	// HAS_FLAGS, SEND_FLUSH, SEND_FUA, SEND_TRIM, SEND_WRITE_ZEROES
	transmissionFlags = 1 | 4 | 8 | 0x20 | 0x40

	eIO, eInval, eNoSpc = 5, 22, 28
)

var be = binary.BigEndian

func (s *Server) accept() {
	for {
		c, err := s.ln.Accept()

		if err != nil {
			return
		}

		s.mu.Lock()

		s.clients++

		s.mu.Unlock()
		go s.serve(c)
	}
}

func readFull(c net.Conn, n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := io.ReadFull(c, b)

	return b, err
}

// option is what a client asks for before the disk's I/O starts.
type option struct{ id, length uint32 }

func readOption(c net.Conn) (o option, err error) {
	h, err := readFull(c, 16)

	if err != nil {
		return o, err
	}

	if be.Uint64(h) != ihaveopt {
		return o, errors.New("bad option magic")
	}

	o = option{id: be.Uint32(h[8:]), length: be.Uint32(h[12:])}
	_, err = io.CopyN(io.Discard, c, int64(o.length)) // (the name of the export: there is one only)

	return o, err
}

// reply answers an option.
func (o option) reply(c net.Conn, typ uint32, data []byte) error {
	h := make([]byte, 20, 20+len(data))

	be.PutUint64(h[0:], optReplyMagic)
	be.PutUint32(h[8:], o.id)
	be.PutUint32(h[12:], typ)
	be.PutUint32(h[16:], uint32(len(data)))

	_, err := c.Write(append(h, data...))

	return err
}

// handshake greets a client and answers its options, until it wants to start with the disk's I/O.
func (s *Server) handshake(c net.Conn) error {
	hello := make([]byte, 18)

	be.PutUint64(hello[0:], nbdMagic)
	be.PutUint64(hello[8:], ihaveopt)
	be.PutUint16(hello[16:], 1|2) // FIXED_NEWSTYLE, NO_ZEROES

	if _, err := c.Write(hello); err != nil {
		return err
	}

	flags, err := readFull(c, 4)

	if err != nil {
		return err
	}

	noZeroes := be.Uint32(flags)&2 != 0
	export := be.AppendUint16(be.AppendUint64(nil, uint64(s.size)), transmissionFlags)

	for {
		o, err := readOption(c)

		if err != nil {
			return err
		}

		switch o.id {
		case optExportName:
			if !noZeroes {
				export = append(export, make([]byte, 124)...)
			}

			_, err := c.Write(export)

			return err
		case optGo, optInfo:
			blocks := be.AppendUint16(nil, infoBlockSize)

			for _, size := range []uint32{1, 4096, 32 << 20} { // the smallest, the best, the biggest
				blocks = be.AppendUint32(blocks, size)
			}

			err = errors.Join(o.reply(c, repInfo, append(be.AppendUint16(nil, infoExport), export...)),
				o.reply(c, repInfo, blocks), o.reply(c, repAck, nil))

			if err != nil || o.id == optGo {
				return err
			}
		case optAbort:
			_ = o.reply(c, repAck, nil)

			return errors.New("client aborted")
		case optList:
			const name = "disk"
			err = errors.Join(o.reply(c, repServer, append(be.AppendUint32(nil, uint32(len(name))), name...)), o.reply(c, repAck, nil))
		default:
			err = o.reply(c, repErrUnsup, nil)
		}

		if err != nil {
			return err
		}
	}
}

// request is one of the disk's I/O.
type request struct {
	typ     uint16
	fua     bool
	handle  uint64
	off, n  int64
	payload []byte // of a write
}

func readRequest(c net.Conn) (r request, err error) {
	h, err := readFull(c, 28)

	if err != nil {
		return r, err
	}

	if be.Uint32(h) != reqMagic {
		return r, errors.New("bad request magic")
	}

	r = request{fua: be.Uint16(h[4:])&cmdFlagFUA != 0, typ: be.Uint16(h[6:]), handle: be.Uint64(h[8:]),
		off: int64(be.Uint64(h[16:])), n: int64(be.Uint32(h[24:]))}

	if r.typ == cmdWrite {
		r.payload, err = readFull(c, int(r.n))
	}

	return r, err
}

func (r request) writes() bool {
	return r.typ == cmdWrite || r.typ == cmdWriteZeroes || r.typ == cmdTrim
}

func (s *Server) serve(c net.Conn) {
	defer func() {
		c.Close()
		s.mu.Lock()

		s.clients--

		s.mu.Unlock()
	}()

	if s.handshake(c) != nil {
		return
	}

	for {
		r, err := readRequest(c)

		if err != nil || r.typ == cmdDisc {
			return
		}

		data, errno, ok := s.perform(r)

		if !ok {
			return
		}

		h := make([]byte, 16, 16+len(data))

		be.PutUint32(h, simpleReplyMagic)
		be.PutUint32(h[4:], errno)
		be.PutUint64(h[8:], r.handle)

		if _, err := c.Write(append(h, data...)); err != nil {
			return
		}
	}
}

// perform does what a request wants; not ok: the server has been stopped.
func (s *Server) perform(r request) (data []byte, errno uint32, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.f == nil {
		return nil, 0, false
	}

	if a := s.armed; a != nil && r.writes() {
		a.left--

		if a.left <= 0 && !a.fired {
			s.armed = nil
			a.fired = true

			a.done <- s.crashLocked(a.seed, a.p)
		}
	}

	if errno = s.fault(r); errno != 0 {
		return nil, errno, true
	}

	data, err := s.access(r)

	switch {
	case errors.Is(err, syscall.ENOSPC):
		return nil, eNoSpc, true
	case errors.Is(err, errUnknown):
		return nil, eInval, true
	case err != nil:
		return nil, eIO, true
	}

	return data, 0, true
}

// fault is the error a request gets before the disk's contents matter, or 0.
func (s *Server) fault(r request) uint32 {
	switch {
	case s.off:
		s.stats.FailedWhileOff++

		return eIO
	case s.refuse && r.writes():
		s.stats.Refused++

		return eIO
	case (r.typ == cmdRead || r.writes()) && r.off+r.n > s.size:
		if r.typ == cmdWrite {
			return eNoSpc
		}

		return eInval
	// (QEMU makes an aborted command of eIO, which Windows tries again for 30 seconds)
	case (r.typ == cmdWrite || r.typ == cmdWriteZeroes) && s.unwritable(r.off, r.n):
		s.stats.FailedWrites++

		return eInval
	case r.typ == cmdRead && s.unreadable(r.off, r.n):
		s.stats.FailedReads++

		return eInval
	}

	return 0
}

var errUnknown = errors.New("unknown command")

func (s *Server) access(r request) ([]byte, error) {
	switch r.typ {
	case cmdRead:
		s.stats.Reads++

		return s.read(r.off, r.n)
	case cmdWrite:
		s.stats.Writes++
		s.stats.BytesWritten += r.n

		if r.fua {
			s.stats.FUAWrites++
		}

		return nil, s.write(r.off, r.payload, r.fua)
	case cmdWriteZeroes:
		s.stats.WriteZeroes++

		return nil, s.write(r.off, make([]byte, r.n), r.fua)
	case cmdTrim:
		// a trimmed range may read back as anything: model it as zeroes, volatile
		s.stats.Trims++

		return nil, s.write(r.off, make([]byte, r.n), false)
	case cmdFlush:
		s.stats.Flushes++

		return nil, s.flush()
	}

	return nil, errUnknown
}
