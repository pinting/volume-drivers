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

// The model of "fsx journal" (must match fsx/journal.c): a deterministic sequence of durable file
// operations, each acknowledged in a log only once it is durable.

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

// journalConfig is what operation k makes of config.dat.
func journalConfig(seed uint64, k int) []byte {
	size := 300 + k%40*100

	if k%10 == 4 {
		size = 100000 + k
	}

	return Bytes(seed, uint64(4000000+k), size)
}

// scheduleStep lists the operations of step k in order.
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

// parseAcks reads an ack log. (A line without its terminator wasn't completely written.)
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

// findNext returns the operation that follows the acknowledged ones, which must be as scheduled.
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

// target is the file an operation changes.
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

// CheckJournal replays the acknowledged operations of a journal run (ackText: the ack log,
// CRLF line ends) and compares the directory's files (got: name -> sha256). Only the operation
// after them may have been done, or half done. splitReplace: the file system may leave a replace
// that a power cut interrupted halfway (config.dat gone, config.tmp complete). It returns the
// problems and the number of acknowledged operations.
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

	allowed := []string{next.target(), "config.dat", "config.tmp"} // (a leftover temporary file is fine)

	for _, name := range slices.Sorted(maps.Keys(got)) {
		if files[name] == "" && !slices.Contains(allowed, name) {
			problems = append(problems, name+": exists but shouldn't (deleted, or never acknowledged)")
		}
	}

	return problems
}

// isConfigAllowed says whether config.dat is as the last acknowledged replace left it (last; nil: there was none),
// or as the one that comes next may.
func isConfigAllowed(seed uint64, last []byte, next journalOp, got map[string]string, splitReplace bool) bool {
	is := got["config.dat"] // ("": it's missing)

	if last == nil && is == "" || last != nil && is == hash(last) {
		return true
	}

	if next.op != 'R' {
		return false
	}

	pending := hash(journalConfig(seed, next.k))

	// (or the new version is whole, under its temporary name)
	return is == pending || is == "" && splitReplace && got["config.tmp"] == pending
}

// replayJournal returns the SHA-256 of the files, and config.dat's contents, that the acknowledged
// operations leave. Step k changes no file older than k-10, so only the last few are kept in memory:
// a run writes gigabytes.
func replayJournal(seed uint64, acks []journalOp) (map[string]string, []byte) {
	var config []byte

	hashes := map[string]string{}
	files := map[int][]byte{} // those that may still change, by their step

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

// overwrite does the 'O' of step k to the contents of its file, which may have been cut in half since it was written.
func overwrite(data []byte, seed uint64, k int) {
	size := journalSize(seed, k-3)
	off := int(U64(seed, uint64(3000000+k)) % uint64(size))
	length := int(1 + U64(seed, uint64(3000000+k+500000))%70000)
	end := min(off+length, size, len(data))

	if off < end {
		copy(data[off:end], Bytes(seed, uint64(3000000+k+900000), end-off))
	}
}
