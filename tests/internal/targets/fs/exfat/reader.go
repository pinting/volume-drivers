// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package exfat

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"unicode/utf16"
)

const signature = "EXFAT   "

// Types of directory entries.
const (
	fileEntry   = 0x85
	streamEntry = 0xC0
	nameEntry   = 0xC1
)

const entrySize = 32

var le = binary.LittleEndian

// reader is a minimal read-only implementation of exFAT.
type reader struct {
	file        *os.File
	fatOff      int64
	heapOff     int64
	clusters    uint32
	root        uint32
	clusterSize int64
}

// entry is a file or directory, parsed from its set of directory entries.
type entry struct {
	name       string
	dir        bool
	first      uint32 // first cluster
	valid      uint64
	size       uint64
	contiguous bool // the clusters are contiguous and not in the FAT
}

func openReader(path string) (*reader, error) {
	file, err := os.Open(path)

	if err != nil {
		return nil, err
	}

	boot := make([]byte, 512)

	if _, err := file.ReadAt(boot, 0); err != nil || string(boot[3:11]) != signature {
		file.Close()

		return nil, fmt.Errorf("%s: not exFAT", path)
	}

	sectorShift := boot[108]

	return &reader{
		file:        file,
		fatOff:      int64(le.Uint32(boot[80:])) << sectorShift,
		heapOff:     int64(le.Uint32(boot[88:])) << sectorShift,
		clusters:    le.Uint32(boot[92:]),
		root:        le.Uint32(boot[96:]),
		clusterSize: 1 << (sectorShift + boot[109]),
	}, nil
}

// walkRoot calls visit for all files.
func (r *reader) walkRoot(visit func(path string, e entry) error) error {
	data, err := r.readRoot()

	if err != nil {
		return err
	}

	return r.walk(data, "", visit)
}

// walk calls visit for all files below the directory with these contents.
func (r *reader) walk(data []byte, prefix string, visit func(path string, e entry) error) error {
	for len(data) >= entrySize && data[0] != 0 {
		if data[0] != fileEntry {
			data = data[entrySize:]

			continue
		}

		e, length, err := parseEntrySet(data)

		if err != nil {
			return fmt.Errorf("directory /%s: %w", prefix, err)
		}

		if err := r.visitEntry(e, prefix, visit); err != nil {
			return err
		}

		data = data[length:]
	}

	return nil
}

func (r *reader) visitEntry(e entry, prefix string, visit func(path string, e entry) error) error {
	if !e.dir {
		return visit(prefix+e.name, e)
	}

	data, err := r.readChain(e)

	if err != nil {
		return err
	}

	return r.walk(data, prefix+e.name+"/", visit)
}

// readRoot reads the root directory. There's no entry containing its size, so this follows the FAT
// until the end marker.
func (r *reader) readRoot() ([]byte, error) {
	var data []byte

	for cluster := r.root; r.isCluster(cluster); {
		part, err := r.readCluster(cluster)

		if err != nil {
			return nil, err
		}

		data = append(data, part...)
		cluster, err = r.readFAT(cluster)

		if err != nil {
			return nil, err
		}
	}

	return data, nil
}

// readChain reads the clusters of a file or directory.
func (r *reader) readChain(e entry) ([]byte, error) {
	if e.first == 0 {
		return []byte{}, nil
	}

	data := make([]byte, 0, e.size)
	cluster := e.first

	for uint64(len(data)) < e.size {
		part, err := r.readCluster(cluster)

		if err != nil {
			return nil, err
		}

		data = append(data, part...)

		if e.contiguous {
			cluster++

			continue
		}

		cluster, err = r.readFAT(cluster)

		if err != nil {
			return nil, err
		}
	}

	return data[:e.size], nil
}

func (r *reader) isCluster(cluster uint32) bool {
	return cluster >= 2 && cluster < r.clusters+2
}

func (r *reader) readCluster(cluster uint32) ([]byte, error) {
	if !r.isCluster(cluster) {
		return nil, fmt.Errorf("bad cluster %d", cluster)
	}

	data := make([]byte, r.clusterSize)
	_, err := r.file.ReadAt(data, r.heapOff+int64(cluster-2)*r.clusterSize)

	return data, err
}

func (r *reader) readFAT(cluster uint32) (uint32, error) {
	data := make([]byte, 4)
	_, err := r.file.ReadAt(data, r.fatOff+int64(cluster)*4)

	return le.Uint32(data), err
}

// parseEntrySet parses the set of entries at the start of data, beginning with the file entry, and
// also returns its length.
func parseEntrySet(data []byte) (entry, int, error) {
	length := entrySize * (int(data[1]) + 1)

	if length < 2*entrySize || length > len(data) {
		return entry{}, 0, errors.New("truncated directory entry set")
	}

	stream := data[entrySize : 2*entrySize]

	if stream[0] != streamEntry {
		return entry{}, 0, errors.New("missing stream extension")
	}

	name, err := parseName(data[2*entrySize:length], int(stream[3]))

	if err != nil {
		return entry{}, 0, err
	}

	e := entry{
		name:       name,
		dir:        le.Uint16(data[4:])&0x10 != 0,
		first:      le.Uint32(stream[20:]),
		valid:      le.Uint64(stream[8:]),
		size:       le.Uint64(stream[24:]),
		contiguous: stream[1]&2 != 0,
	}

	if e.valid > e.size {
		return entry{}, 0, fmt.Errorf("%s: %d valid bytes of %d", e.name, e.valid, e.size)
	}

	return e, length, nil
}

func parseName(entries []byte, length int) (string, error) {
	var units []uint16

	for ; len(entries) > 0; entries = entries[entrySize:] {
		if entries[0] != nameEntry {
			return "", errors.New("missing file name entry")
		}

		for i := 2; i < entrySize; i += 2 {
			units = append(units, le.Uint16(entries[i:]))
		}
	}

	return string(utf16.Decode(units[:min(length, len(units))])), nil
}
