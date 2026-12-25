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

// The model of "fsx journal" (must match fsx.c): a deterministic sequence of durable file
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

// journalSchedule lists the operations of step k in order.
func journalSchedule(k int) []journalOp {
	ops := []journalOp{{'F', k}}

	if k%3 == 2 && k >= 3 {
		ops = append(ops, journalOp{'O', k})
	}

	if k%5 == 4 {
		ops = append(ops, journalOp{'R', k})
	}

	if k%13 == 12 {
		ops = append(ops, journalOp{'T', k})
	}

	if k%11 == 10 {
		ops = append(ops, journalOp{'D', k})
	}

	return ops
}

func journalName(k int) string {
	return fmt.Sprintf("f%06d.bin", k)
}

func hexSHA(b []byte) string {
	h := sha256.Sum256(b)

	return hex.EncodeToString(h[:])
}

// journalAcks reads an ack log. (A line without its terminator wasn't completely written.)
func journalAcks(text string) (acks []journalOp) {
	lines := strings.Split(text, "\r\n")

	for _, l := range lines[:len(lines)-1] {
		p := strings.Fields(l)

		if len(p) != 2 || len(p[0]) != 1 || !strings.Contains("FORTD", p[0]) {
			continue
		}

		if k, err := strconv.Atoi(p[1]); err == nil {
			acks = append(acks, journalOp{p[0][0], k})
		}
	}

	return acks
}

// journalNext returns the operation that follows the acknowledged ones, which must be as scheduled.
func journalNext(acks []journalOp) (journalOp, error) {
	i := 0

	for k := 0; ; k++ {
		for _, op := range journalSchedule(k) {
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
	}

	return journalName(o.k)
}

// JournalCheck replays the acknowledged operations of a journal run (ackText: the ack log,
// CRLF line ends) and compares the directory's files (got: name -> sha256). Only the operation
// after them may have been done, or half done. splitReplace: the file system may leave a replace
// that a power cut interrupted halfway (config.dat gone, config.tmp complete). It returns the
// problems and the number of acknowledged operations.
func JournalCheck(seed uint64, ackText string, got map[string]string, splitReplace bool) ([]string, int, error) {
	acks := journalAcks(ackText)
	next, err := journalNext(acks)

	if err != nil {
		return nil, 0, err
	}

	files, config := journalReplay(seed, acks)

	var problems []string

	for _, name := range slices.Sorted(maps.Keys(files)) {
		h, ok := got[name]

		switch {
		case name == next.target():
		case !ok:
			problems = append(problems, name+": missing (acknowledged as durable)")
		case h != files[name]:
			problems = append(problems, name+": wrong content (acknowledged as durable)")
		}
	}

	if !journalConfigAllowed(seed, config, next, got, splitReplace) {
		what := "torn or stale"

		if got["config.dat"] == "" {
			what = "missing"
		}

		problems = append(problems, "config.dat is neither the last acknowledged version nor the one being written ("+what+")")
	}

	for _, name := range slices.Sorted(maps.Keys(got)) {
		// (a leftover temporary file is fine)
		if files[name] == "" && name != next.target() && name != "config.dat" && name != "config.tmp" {
			problems = append(problems, name+": exists but shouldn't (deleted, or never acknowledged)")
		}
	}

	return problems, len(acks), nil
}

// journalConfigAllowed says whether config.dat is as the last acknowledged replace left it (last; nil: there was none),
// or as the one that comes next may.
func journalConfigAllowed(seed uint64, last []byte, next journalOp, got map[string]string, splitReplace bool) bool {
	is := got["config.dat"] // ("": it's missing)

	if last == nil && is == "" || last != nil && is == hexSHA(last) {
		return true
	}

	if next.op != 'R' {
		return false
	}

	pending := hexSHA(journalConfig(seed, next.k))

	// (or the new version is whole, under its temporary name)
	return is == pending || is == "" && splitReplace && got["config.tmp"] == pending
}

// journalReplay returns the SHA-256 of the files, and config.dat's contents, that the acknowledged
// operations leave. Step k changes no file older than k-10, so only the last few are kept in memory:
// a run writes gigabytes.
func journalReplay(seed uint64, acks []journalOp) (map[string]string, []byte) {
	sums := map[string]string{}
	files := map[int][]byte{} // those that may still change, by their step
	var config []byte

	for _, a := range acks {
		k := a.k

		for t, data := range files {
			if t < k-10 {
				sums[journalName(t)] = hexSHA(data)

				delete(files, t)
			}
		}

		switch a.op {
		case 'F':
			files[k] = Bytes(seed, uint64(1000000+k), journalSize(seed, k))
		case 'O':
			t := k - 3
			tsize := journalSize(seed, t)
			off := int(U64(seed, uint64(3000000+k)) % uint64(tsize))
			ln := int(1 + U64(seed, uint64(3000000+k+500000))%70000)

			if off+ln > tsize {
				ln = tsize - off
			}

			if cur, ok := files[t]; ok && off < len(cur) {
				ln = min(ln, len(cur)-off)

				copy(cur[off:off+ln], Bytes(seed, uint64(3000000+k+900000), ln))
			}
		case 'R':
			config = journalConfig(seed, k)
		case 'T':
			if cur, ok := files[k-6]; ok {
				files[k-6] = cur[:len(cur)/2]
			}
		case 'D':
			delete(files, k-10)
		}
	}

	for t, data := range files {
		sums[journalName(t)] = hexSHA(data)
	}

	return sums, config
}
