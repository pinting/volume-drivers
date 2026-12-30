// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package nbdcache

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"syscall"
	"time"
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
		conn, err := s.listener.Accept()

		if err != nil {
			return
		}

		s.countClient(1)

		go s.serve(conn)
	}
}

func (s *Server) countClient(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.clients += n
}

func readFull(c net.Conn, n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := io.ReadFull(c, b)

	return b, err
}

// request is an I/O request for the disk.
type request struct {
	typ     uint16
	fua     bool
	handle  uint64
	off, n  int64
	payload []byte // for writes
}

func readRequest(conn net.Conn) (request, error) {
	header, err := readFull(conn, 28)

	if err != nil {
		return request{}, err
	}

	if be.Uint32(header) != reqMagic {
		return request{}, errors.New("bad request magic")
	}

	r := request{
		fua:    be.Uint16(header[4:])&cmdFlagFUA != 0,
		typ:    be.Uint16(header[6:]),
		handle: be.Uint64(header[8:]),
		off:    int64(be.Uint64(header[16:])),
		n:      int64(be.Uint32(header[24:])),
	}

	if r.typ == cmdWrite {
		r.payload, err = readFull(conn, int(r.n))
	}

	return r, err
}

func (r request) isWrite() bool {
	return r.typ == cmdWrite || r.typ == cmdWriteZeroes || r.typ == cmdTrim
}

func (s *Server) serve(conn net.Conn) {
	defer s.countClient(-1)
	defer conn.Close()

	if s.handshake(conn) != nil {
		return
	}

	var replies sync.Mutex

	for {
		r, err := readRequest(conn)

		if err != nil || r.typ == cmdDisc {
			return
		}

		data, errno, err := s.perform(r)

		if err != nil {
			return
		}

		reply := be.AppendUint32(nil, simpleReplyMagic)
		reply = be.AppendUint32(reply, errno)
		reply = be.AppendUint64(reply, r.handle)

		send := func() error {
			replies.Lock()
			defer replies.Unlock()

			_, err := conn.Write(append(reply, data...))

			return err
		}

		if r.typ == cmdFlush {
			if delay := s.getFlushDelay(); delay > 0 {
				time.AfterFunc(delay, func() { _ = send() })

				continue
			}
		}

		if send() != nil {
			return
		}
	}
}

// perform executes a request. It returns the data for a read, and the error for the client.
func (s *Server) perform(r request) ([]byte, uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.file == nil {
		return nil, 0, errStopped
	}

	s.countDown(r)

	if errno := s.findFault(r); errno != 0 {
		return nil, errno, nil
	}

	data, err := s.access(r)

	switch {
	case errors.Is(err, syscall.ENOSPC):
		return nil, eNoSpc, nil
	case errors.Is(err, errUnknown):
		return nil, eInval, nil
	case err != nil:
		return nil, eIO, nil
	default:
		return data, 0, nil
	}
}

var (
	errUnknown = errors.New("unknown command")
	errStopped = errors.New("the server has been stopped")
)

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
		// A trimmed range can contain anything, so treat it as volatile zeroes.
		s.stats.Trims++

		return nil, s.write(r.off, make([]byte, r.n), false)
	case cmdFlush:
		s.stats.Flushes++

		return nil, s.flush()
	default:
		return nil, errUnknown
	}
}
