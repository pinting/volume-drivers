// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package pattern

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// WriteImage writes a plaintext payload of size bytes, with all units at generation 0.
func WriteImage(path string, size int64, seed uint64) error {
	file, err := os.Create(path)

	if err != nil {
		return err
	}

	w := bufio.NewWriterSize(file, 4<<20)
	content := make([]byte, UnitSize)

	for unit := range uint64(size) / UnitSize {
		FillUnit(content, seed, unit, 0)

		_, _ = w.Write(content) // any error gets returned by Flush
	}

	return errors.Join(w.Flush(), file.Close())
}

// CheckAfterCrash checks a decrypted payload, which is at offset in image, after the power was cut
// during epoch acked+1. Every unit has to be at its generation after epoch acked, or at acked+1 if
// this epoch writes to it. Trimmed units can contain anything. It returns up to about 30 problems.
func (s *Schedule) CheckAfterCrash(image string, acked int, offset int64) ([]string, error) {
	file, err := os.Open(image)

	if err != nil {
		return nil, err
	}

	defer file.Close()

	var problems []string

	stored := s.Replay(acked)
	inFlight := slices.Clone(stored)
	writes, trims := s.Epoch(acked + 1)

	s.mark(inFlight, writes, uint64(acked+1))
	s.mark(stored, trims, Trimmed)

	r := bufio.NewReaderSize(io.NewSectionReader(file, offset, int64(s.units)*UnitSize), 4<<20)
	got := make([]byte, UnitSize)

	for unit := range s.units {
		if _, err := io.ReadFull(r, got); err != nil {
			return nil, fmt.Errorf("%s: short read at unit %d: %w", image, unit, err)
		}

		if stored[unit] == Trimmed || s.holds(got, unit, stored[unit]) || s.holds(got, unit, inFlight[unit]) {
			continue
		}

		if len(problems) >= 30 {
			return append(problems, "..."), nil
		}

		problems = append(problems, fmt.Sprintf("unit %d: neither generation %d nor an in-flight write", unit, stored[unit]))
	}

	return problems, nil
}

func (s *Schedule) holds(got []byte, unit, generation uint64) bool {
	var want [UnitSize]byte

	FillUnit(want[:], s.seed, unit, generation)

	return bytes.Equal(got, want[:])
}

// ParseGenMap parses the final state written by blktest, which consists of run-length encoded lines
// "start count gen".
func ParseGenMap(text string) ([]uint64, error) {
	var generations []uint64

	for _, line := range strings.Split(text, "\n") {
		var start, count, generation uint64

		if n, _ := fmt.Sscan(line, &start, &count, &generation); n != 3 {
			continue
		}

		if start != uint64(len(generations)) {
			return nil, fmt.Errorf("gap in the generation map at unit %d", len(generations))
		}

		generations = append(generations, slices.Repeat([]uint64{generation}, int(count))...)
	}

	return generations, nil
}
