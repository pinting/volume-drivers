// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package nbdcache

import (
	"errors"
	"io"
	"net"
)

// option is an option sent by the client before it starts doing I/O.
type option struct {
	id     uint32
	length uint32
}

func readOption(conn net.Conn) (option, error) {
	header, err := readFull(conn, 16)

	if err != nil {
		return option{}, err
	}

	if be.Uint64(header) != ihaveopt {
		return option{}, errors.New("bad option magic")
	}

	o := option{id: be.Uint32(header[8:]), length: be.Uint32(header[12:])}
	_, err = io.CopyN(io.Discard, conn, int64(o.length)) // skip the name of the export, as there's only one

	return o, err
}

// reply sends the reply to an option.
func (o option) reply(conn net.Conn, typ uint32, data []byte) error {
	reply := be.AppendUint64(nil, optReplyMagic)
	reply = be.AppendUint32(reply, o.id)
	reply = be.AppendUint32(reply, typ)
	reply = be.AppendUint32(reply, uint32(len(data)))
	_, err := conn.Write(append(reply, data...))

	return err
}

// handshake greets a client and replies to its options, until it wants to start doing I/O.
func (s *Server) handshake(conn net.Conn) error {
	hello := be.AppendUint64(nil, nbdMagic)
	hello = be.AppendUint64(hello, ihaveopt)
	hello = be.AppendUint16(hello, 1|2) // FIXED_NEWSTYLE, NO_ZEROES

	if _, err := conn.Write(hello); err != nil {
		return err
	}

	flags, err := readFull(conn, 4)

	if err != nil {
		return err
	}

	noZeroes := be.Uint32(flags)&2 != 0

	for {
		o, err := readOption(conn)

		if err != nil {
			return err
		}

		if o.id == optExportName {
			return s.sendExport(conn, noZeroes)
		}

		if err := s.answer(conn, o); err != nil || o.id == optGo {
			return err
		}
	}
}

// describeExport returns the disk's size and what it supports.
func (s *Server) describeExport() []byte {
	return be.AppendUint16(be.AppendUint64(nil, uint64(s.size)), transmissionFlags)
}

// sendExport is for old clients. These don't get a reply to the option, only the export.
func (s *Server) sendExport(conn net.Conn, noZeroes bool) error {
	export := s.describeExport()

	if !noZeroes {
		export = append(export, make([]byte, 124)...)
	}

	_, err := conn.Write(export)

	return err
}

func (s *Server) answer(conn net.Conn, o option) error {
	switch o.id {
	case optGo, optInfo:
		return s.sendInfo(conn, o)
	case optAbort:
		_ = o.reply(conn, repAck, nil)

		return errors.New("client aborted")
	case optList:
		const name = "disk"

		return errors.Join(
			o.reply(conn, repServer, append(be.AppendUint32(nil, uint32(len(name))), name...)),
			o.reply(conn, repAck, nil),
		)
	default:
		return o.reply(conn, repErrUnsup, nil)
	}
}

func (s *Server) sendInfo(conn net.Conn, o option) error {
	export := append(be.AppendUint16(nil, infoExport), s.describeExport()...)
	blocks := be.AppendUint16(nil, infoBlockSize)

	for _, size := range []uint32{1, 4096, 32 << 20} { // minimum, preferred and maximum block size
		blocks = be.AppendUint32(blocks, size)
	}

	return errors.Join(o.reply(conn, repInfo, export), o.reply(conn, repInfo, blocks), o.reply(conn, repAck, nil))
}
