// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package pattern

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// The model for "fsx journal", which has to match fsx/journal.c. This is a predetermined sequence
// of durable operations on files. Each is only added to a log once it's durable.

type journalOp struct {
	op byte
	k  int
}

func journalSize(seed uint64, k int) int {
	limit := uint64(200 << 10)

	switch k % 7 {
	case 0:
		limit = 3 << 20
	case 2, 5:
		limit = 5000
	}

	return int(1 + U64(seed, uint64(2000000+k))%limit)
}

// journalConfig returns the contents of config.dat after operation k.
func journalConfig(seed uint64, k int) []byte {
	size := 300 + k%40*100

	if k%10 == 4 {
		size = 100000 + k
	}

	return Bytes(seed, uint64(4000000+k), size)
}

// scheduleStep returns the operations of step k in order.
func scheduleStep(k int) []journalOp {
	ops := []journalOp{{op: 'F', k: k}}

	if k%3 == 2 && k >= 3 {
		ops = append(ops, journalOp{op: 'O', k: k})
	}

	if k%5 == 4 {
		ops = append(ops, journalOp{op: 'R', k: k})
	}

	if k%13 == 12 {
		ops = append(ops, journalOp{op: 'T', k: k})
	}

	if k%11 == 10 {
		ops = append(ops, journalOp{op: 'D', k: k})
	}

	return ops
}

func journalName(k int) string {
	return fmt.Sprintf("f%06d.bin", k)
}

func hash(b []byte) string {
	h := sha256.Sum256(b)

	return hex.EncodeToString(h[:])
}

// parseAcks parses a log. If a line has no terminator it wasn't completely written.
func parseAcks(text string) []journalOp {
	var acks []journalOp

	lines := strings.Split(text, "\r\n")

	for _, line := range lines[:len(lines)-1] {
		fields := strings.Fields(line)

		if len(fields) != 2 || len(fields[0]) != 1 || !strings.Contains("FORTD", fields[0]) {
			continue
		}

		if k, err := strconv.Atoi(fields[1]); err == nil {
			acks = append(acks, journalOp{op: fields[0][0], k: k})
		}
	}

	return acks
}

// findNext returns the operation after the ones in the log, which have to match the schedule.
func findNext(acks []journalOp) (journalOp, error) {
	i := 0

	for k := 0; ; k++ {
		for _, op := range scheduleStep(k) {
			if i == len(acks) {
				return op, nil
			}

			if acks[i] != op {
				return op, fmt.Errorf("the ack log doesn't follow the schedule at entry %d (%c %d)", i, acks[i].op, acks[i].k)
			}

			i++
		}
	}
}

// target returns the file that an operation changes.
func (o journalOp) target() string {
	switch o.op {
	case 'O':
		return journalName(o.k - 3)
	case 'T':
		return journalName(o.k - 6)
	case 'D':
		return journalName(o.k - 10)
	case 'R':
		return "config.dat"
	default:
		return journalName(o.k)
	}
}

// CheckJournal replays the operations in the log of a journal run (ackText, with CRLF) and compares
// the result with the files in the directory (got, which maps names to SHA-256). The operation
// after these is the only one which can have been done, wholly or partly. splitReplace means that
// the filesystem is allowed to leave a replacement half done after a power cut, i.e. with
// config.dat gone but config.tmp complete. It returns the problems and the number of operations in
// the log.
func CheckJournal(seed uint64, ackText string, got map[string]string, splitReplace bool) ([]string, int, error) {
	acks := parseAcks(ackText)
	next, err := findNext(acks)

	if err != nil {
		return nil, 0, err
	}

	files, config := replayJournal(seed, acks)
	problems := findLostFiles(files, got, next)

	if !isConfigAllowed(seed, config, next, got, splitReplace) {
		what := "torn or stale"

		if got["config.dat"] == "" {
			what = "missing"
		}

		problems = append(problems, "config.dat is neither the last acknowledged version nor the one being written ("+what+")")
	}

	return append(problems, findExtraFiles(files, got, next)...), len(acks), nil
}

func findLostFiles(files, got map[string]string, next journalOp) []string {
	var problems []string

	for _, name := range slices.Sorted(maps.Keys(files)) {
		hash, ok := got[name]

		switch {
		case name == next.target():
		case !ok:
			problems = append(problems, name+": missing (acknowledged as durable)")
		case hash != files[name]:
			problems = append(problems, name+": wrong content (acknowledged as durable)")
		}
	}

	return problems
}

func findExtraFiles(files, got map[string]string, next journalOp) []string {
	var problems []string

	allowed := []string{next.target(), "config.dat", "config.tmp"} // a leftover temporary file is fine

	for _, name := range slices.Sorted(maps.Keys(got)) {
		if files[name] == "" && !slices.Contains(allowed, name) {
			problems = append(problems, name+": exists but shouldn't (deleted, or never acknowledged)")
		}
	}

	return problems
}

// isConfigAllowed returns whether config.dat contains the result of the last replacement in the log
// (last, or nil if there wasn't one), or that of the next operation.
func isConfigAllowed(seed uint64, last []byte, next journalOp, got map[string]string, splitReplace bool) bool {
	is := got["config.dat"] // "" if it's missing

	if last == nil && is == "" || last != nil && is == hash(last) {
		return true
	}

	if next.op != 'R' {
		return false
	}

	pending := hash(journalConfig(seed, next.k))

	// or the new version is complete but still has its temporary name
	return is == pending || is == "" && splitReplace && got["config.tmp"] == pending
}

// replayJournal returns the SHA-256 of all files and the contents of config.dat after the
// operations in the log. Step k never changes a file older than k-10. We only keep these in memory,
// as a run writes several gigabytes.
func replayJournal(seed uint64, acks []journalOp) (map[string]string, []byte) {
	var config []byte

	hashes := map[string]string{}
	files := map[int][]byte{} // the files that could still change, by step

	for _, ack := range acks {
		k := ack.k

		for step, data := range files {
			if step < k-10 {
				hashes[journalName(step)] = hash(data)

				delete(files, step)
			}
		}

		switch ack.op {
		case 'F':
			files[k] = Bytes(seed, uint64(1000000+k), journalSize(seed, k))
		case 'O':
			overwrite(files[k-3], seed, k)
		case 'R':
			config = journalConfig(seed, k)
		case 'T':
			if data, ok := files[k-6]; ok {
				files[k-6] = data[:len(data)/2]
			}
		case 'D':
			delete(files, k-10)
		}
	}

	for step, data := range files {
		hashes[journalName(step)] = hash(data)
	}

	return hashes, config
}

// overwrite does the overwriting ('O') of step k to the contents of its file, which might have been
// truncated to half its size since it was written.
func overwrite(data []byte, seed uint64, k int) {
	size := journalSize(seed, k-3)
	off := int(U64(seed, uint64(3000000+k)) % uint64(size))
	length := int(1 + U64(seed, uint64(3000000+k+500000))%70000)
	end := min(off+length, size, len(data))

	if off < end {
		copy(data[off:end], Bytes(seed, uint64(3000000+k+900000), end-off))
	}
}
