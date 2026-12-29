// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package pattern

import (
	"slices"
)

// Extent is a range of sectors.
type Extent struct {
	Start uint64
	Count uint64
}

// Schedule works out what "blktest run" writes and trims in each epoch, see plan_epoch in
// guest/blktest. This only depends on the seed and the device's geometry.
type Schedule struct {
	seed           uint64
	ios            int
	trims          int
	maxSectors     uint64
	sectors        uint64 // size of the volume
	units          uint64 // size of the volume
	unitsPerSector uint64
}

// NewSchedule returns the schedule for a run on a volume of size bytes.
func NewSchedule(seed uint64, size int64, sector int, ios, maxSectors, trims int) *Schedule {
	sectors := uint64(size) / uint64(sector)

	return &Schedule{
		seed:           seed,
		ios:            ios,
		trims:          trims,
		maxSectors:     min(uint64(maxSectors), sectors),
		sectors:        sectors,
		units:          uint64(size) / UnitSize,
		unitsPerSector: uint64(sector) / UnitSize,
	}
}

// Epoch returns the writes and trims of epoch e, starting from 1.
func (s *Schedule) Epoch(e int) ([]Extent, []Extent) {
	r := NewRng(s.seed, uint64(1000+e))
	busy := make([]bool, s.sectors)
	writes := s.pick(r, busy, s.ios, s.maxSectors)
	trims := s.pick(r, busy, s.trims, s.maxSectors*4)

	return writes, trims
}

// Replay returns the generation of each unit after this number of epochs.
func (s *Schedule) Replay(epochs int) []uint64 {
	generations := make([]uint64, s.units)

	for e := 1; e <= epochs; e++ {
		writes, trims := s.Epoch(e)

		s.mark(generations, writes, uint64(e))
		s.mark(generations, trims, Trimmed)
	}

	return generations
}

// pick chooses up to tries ranges of sectors, leaving out any that include a busy sector.
func (s *Schedule) pick(r *Rng, busy []bool, tries int, maxCount uint64) []Extent {
	var picked []Extent

	for range tries {
		count := min(1+r.Next()%maxCount, s.sectors)
		start := r.Next() % (s.sectors - count + 1)
		run := busy[start : start+count]

		if slices.Contains(run, true) {
			continue
		}

		for i := range run {
			run[i] = true
		}

		picked = append(picked, Extent{Start: start, Count: count})
	}

	return picked
}

func (s *Schedule) mark(generations []uint64, extents []Extent, generation uint64) {
	for _, extent := range extents {
		first, end := extent.Start*s.unitsPerSector, (extent.Start+extent.Count)*s.unitsPerSector

		for unit := first; unit < end; unit++ {
			generations[unit] = generation
		}
	}
}
