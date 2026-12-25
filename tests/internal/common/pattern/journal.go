// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package pattern

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

func journalName(k int) string { return fmt.Sprintf("f%06d.bin", k) }

func hexSHA(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// JournalCheck replays the acknowledged operations of a journal run (ackText: the ack log,
// CRLF line ends; a line without its terminator wasn't completely written) and compares the
// directory's files (got: name -> sha256). splitReplace: the file system may leave a replace
// that a power cut interrupted halfway (config.dat gone, config.tmp complete). It returns the
// problems and the number of acknowledged operations.
func JournalCheck(seed uint64, ackText string, got map[string]string, splitReplace bool) ([]string, int, error) {
	lines := strings.Split(ackText, "\r\n")
	lines = lines[:len(lines)-1]
	var acks []journalOp
	for _, l := range lines {
		p := strings.Fields(l)
		if len(p) == 2 && len(p[0]) == 1 && strings.Contains("FORTD", p[0]) {
			k, err := strconv.Atoi(p[1])
			if err == nil {
				acks = append(acks, journalOp{p[0][0], k})
			}
		}
	}
	last := 0
	if len(acks) > 0 {
		last = acks[len(acks)-1].k + 2
	} else {
		last = 1
	}
	var expected []journalOp
	for k := 0; k < last; k++ {
		expected = append(expected, journalSchedule(k)...)
	}
	for i, a := range acks {
		if i >= len(expected) || expected[i] != a {
			return nil, 0, fmt.Errorf("the ack log doesn't follow the schedule at entry %d (%c %d)", i, a.op, a.k)
		}
	}
	var next *journalOp
	if len(acks) < len(expected) {
		next = &expected[len(acks)]
	}

	files, config := journalReplay(seed, acks)

	uncertain := map[string]bool{"config.tmp": true} // a leftover temporary file is fine
	configAllowed := map[string]bool{}
	if config != nil {
		configAllowed[hexSHA(config)] = true
	} else {
		configAllowed[""] = true // may be missing
	}
	if next != nil {
		k := next.k
		switch next.op {
		case 'F':
			uncertain[journalName(k)] = true
		case 'O':
			uncertain[journalName(k-3)] = true
		case 'T':
			uncertain[journalName(k-6)] = true
		case 'D':
			uncertain[journalName(k-10)] = true
		case 'R':
			uncertain["config.dat"] = true
			pending := hexSHA(journalConfig(seed, k))
			configAllowed[pending] = true
			if splitReplace && got["config.tmp"] == pending {
				configAllowed[""] = true // the new version is whole, under its temporary name
			}
		}
	}

	var problems []string
	for name, want := range files {
		if uncertain[name] {
			continue
		}
		h, ok := got[name]
		switch {
		case !ok:
			problems = append(problems, name+": missing (acknowledged as durable)")
		case h != want:
			problems = append(problems, name+": wrong content (acknowledged as durable)")
		}
	}
	if !configAllowed[got["config.dat"]] {
		what := "torn or stale"
		if _, ok := got["config.dat"]; !ok {
			what = "missing"
		}
		problems = append(problems, "config.dat is neither the last acknowledged version nor the one being written ("+what+")")
	}
	for name := range got {
		if _, ok := files[name]; !ok && !uncertain[name] && name != "config.dat" {
			problems = append(problems, name+": exists but shouldn't (deleted, or never acknowledged)")
		}
	}
	return problems, len(acks), nil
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
