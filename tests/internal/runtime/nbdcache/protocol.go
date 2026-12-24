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

func (s *Server) handshake(c net.Conn) error {
	be := binary.BigEndian
	hello := make([]byte, 18)
	be.PutUint64(hello[0:], nbdMagic)
	be.PutUint64(hello[8:], ihaveopt)
	be.PutUint16(hello[16:], 1|2) // FIXED_NEWSTYLE, NO_ZEROES
	if _, err := c.Write(hello); err != nil {
		return err
	}
	cf, err := readFull(c, 4)
	if err != nil {
		return err
	}
	noZeroes := be.Uint32(cf)&2 != 0
	reply := func(opt, typ uint32, data []byte) error {
		h := make([]byte, 20)
		be.PutUint64(h[0:], optReplyMagic)
		be.PutUint32(h[8:], opt)
		be.PutUint32(h[12:], typ)
		be.PutUint32(h[16:], uint32(len(data)))
		_, err := c.Write(append(h, data...))
		return err
	}
	for {
		h, err := readFull(c, 16)
		if err != nil {
			return err
		}
		if be.Uint64(h) != ihaveopt {
			return errors.New("bad option magic")
		}
		opt, ln := be.Uint32(h[8:]), be.Uint32(h[12:])
		if ln > 0 {
			if _, err := readFull(c, int(ln)); err != nil {
				return err
			}
		}
		switch opt {
		case optExportName:
			b := make([]byte, 10)
			be.PutUint64(b, uint64(s.size))
			be.PutUint16(b[8:], transmissionFlags)
			if !noZeroes {
				b = append(b, make([]byte, 124)...)
			}
			_, err := c.Write(b)
			return err
		case optGo, optInfo:
			ex := make([]byte, 12)
			be.PutUint16(ex, infoExport)
			be.PutUint64(ex[2:], uint64(s.size))
			be.PutUint16(ex[10:], transmissionFlags)
			bs := make([]byte, 14)
			be.PutUint16(bs, infoBlockSize)
			be.PutUint32(bs[2:], 1)
			be.PutUint32(bs[6:], 4096)
			be.PutUint32(bs[10:], 32<<20)
			for _, d := range [][]byte{ex, bs} {
				if err := reply(opt, repInfo, d); err != nil {
					return err
				}
			}
			if err := reply(opt, repAck, nil); err != nil {
				return err
			}
			if opt == optGo {
				return nil
			}
		case optAbort:
			_ = reply(opt, repAck, nil)
			return errors.New("client aborted")
		case optList:
			name := []byte("disk")
			d := make([]byte, 4)
			be.PutUint32(d, uint32(len(name)))
			if err := reply(opt, repServer, append(d, name...)); err != nil {
				return err
			}
			if err := reply(opt, repAck, nil); err != nil {
				return err
			}
		default:
			if err := reply(opt, repErrUnsup, nil); err != nil {
				return err
			}
		}
	}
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
	be := binary.BigEndian
	for {
		h, err := readFull(c, 28)
		if err != nil || be.Uint32(h) != reqMagic {
			return
		}
		flags, typ, handle := be.Uint16(h[4:]), be.Uint16(h[6:]), be.Uint64(h[8:])
		off, ln := int64(be.Uint64(h[16:])), int64(be.Uint32(h[24:]))
		var payload []byte
		if typ == cmdWrite {
			if payload, err = readFull(c, int(ln)); err != nil {
				return
			}
		}
		var errno uint32
		var data []byte
		s.mu.Lock()
		if s.f == nil {
			s.mu.Unlock()
			return
		}
		writes := typ == cmdWrite || typ == cmdWriteZeroes || typ == cmdTrim
		if a := s.armed; a != nil && writes {
			a.left--
			if a.left <= 0 && !a.fired {
				s.armed = nil
				a.fired = true
				a.done <- s.crashLocked(a.seed, a.p)
			}
		}
		fua := flags&cmdFlagFUA != 0
		switch {
		case s.off && typ != cmdDisc:
			errno = eIO
			s.stats.FailedWhileOff++
		case s.refuse && writes:
			errno = eIO
			s.stats.Refused++
		case (typ == cmdRead || writes) && off+ln > s.size:
			errno = eInval
			if typ == cmdWrite {
				errno = eNoSpc
			}
		case (typ == cmdWrite || typ == cmdWriteZeroes) && s.unwritable(off, ln):
			errno = eInval // (as below)
			s.stats.FailedWrites++
		case typ == cmdRead && s.unreadable(off, ln):
			errno = eInval // (QEMU makes an aborted command of eIO, which Windows tries again for 30 seconds)
			s.stats.FailedReads++
		case typ == cmdRead:
			data, err = s.read(off, ln)
			s.stats.Reads++
		case typ == cmdWrite:
			err = s.write(off, payload, fua)
			s.stats.Writes++
			s.stats.BytesWritten += ln
			if fua {
				s.stats.FUAWrites++
			}
		case typ == cmdWriteZeroes:
			err = s.write(off, make([]byte, ln), fua)
			s.stats.WriteZeroes++
		case typ == cmdTrim:
			// a trimmed range may read back as anything: model it as zeroes, volatile
			err = s.write(off, make([]byte, ln), false)
			s.stats.Trims++
		case typ == cmdFlush:
			err = s.flush()
			s.stats.Flushes++
		case typ == cmdDisc:
			s.mu.Unlock()
			return
		default:
			errno = eInval
		}
		s.mu.Unlock()
		if err != nil {
			errno, data = eIO, nil
			if errors.Is(err, syscall.ENOSPC) {
				errno = eNoSpc
			}
		}
		r := make([]byte, 16, 16+len(data))
		be.PutUint32(r, simpleReplyMagic)
		be.PutUint32(r[4:], errno)
		be.PutUint64(r[8:], handle)
		if _, err := c.Write(append(r, data...)); err != nil {
			return
		}
	}
}
