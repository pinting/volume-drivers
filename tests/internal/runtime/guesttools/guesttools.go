// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package guesttools creates the command lines for our own tools in the guest (tests/guest:
// blktest.exe, fsx.exe, ejector.exe) and parses their output.
package guesttools

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// GetVolumeDevice returns the device path of WinLUKS volume n, for raw I/O.
func GetVolumeDevice(n int) string {
	return fmt.Sprintf(`\\?\GLOBALROOT\Device\WinLuksVolume%d`, n)
}

// BlkRun is a "blktest run". Each epoch does random writes that don't overlap (generation e in
// epoch e), checks other extents at the same time, optionally does TRIMs, flushes the volume, and
// adds itself to the log.
type BlkRun struct {
	Device     string
	Seed       uint64
	Epochs     int
	IOs        int
	Threads    int
	MaxSectors int
	Trims      int
	AckLog     string // "" for none
	MapOut     string // file for the final generations, "" for none
	// Flags can be --verify-start, --verify-end, --fresh and --no-flush.
	Flags []string
}

// DefaultVerify checks that the device is at generation 0 at the start, and compares it with the
// model at the end.
var DefaultVerify = []string{"--verify-start", "--verify-end"}

// Args returns the arguments, without the executable.
func (b BlkRun) Args() string {
	return fmt.Sprintf("run %s %d %d %d %d %d %d %s %s %s",
		b.Device, b.Seed, b.Epochs, b.IOs, b.Threads, b.MaxSectors, b.Trims,
		cmp.Or(b.AckLog, "-"), cmp.Or(b.MapOut, "-"), strings.Join(b.Flags, " "))
}

// PSArgs returns the arguments with the device in quotes, for PowerShell's call operator.
func (b BlkRun) PSArgs() string {
	return strings.Replace(b.Args(), b.Device, "'"+b.Device+"'", 1)
}

// Passed returns whether a run was successful, including any checks that it was asked to do.
func (b BlkRun) Passed(out string) bool {
	if !strings.Contains(out, "BLKTEST_OK") {
		return false
	}

	if slices.Contains(b.Flags, "--verify-start") && !strings.Contains(out, "VERIFY start: ok") {
		return false
	}

	return !slices.Contains(b.Flags, "--verify-end") || strings.Contains(out, "VERIFY end: ok")
}

// RegionArgs returns the arguments for "blktest region", which writes or checks a range at a given
// generation.
func RegionArgs(dev string, seed uint64, gen int, verb string, off, length int64) string {
	return fmt.Sprintf("region '%s' %d %d %s %d %d", dev, seed, gen, verb, off, length)
}

// EdgeArgs returns the arguments for "blktest edge", which tests limits, alignment, unusual buffers
// and large transfers.
func EdgeArgs(dev string) string {
	return fmt.Sprintf("edge '%s'", dev)
}

// BenchArgs returns the arguments for "blktest bench".
func BenchArgs(dev string, mib, blockKiB, depth int, random bool) string {
	s := fmt.Sprintf("bench '%s' %d %d %d", dev, mib, blockKiB, depth)

	if random {
		s += " random"
	}

	return s
}

var benchRE = regexp.MustCompile(`write (\d+) MB/s, read (\d+) MB/s`)

// ParseBench returns the write and read speed of a benchmark in MB/s.
func ParseBench(out string) (int, int, bool) {
	found := benchRE.FindStringSubmatch(out)

	if found == nil {
		return 0, 0, false
	}

	write, _ := strconv.Atoi(found[1])
	read, _ := strconv.Atoi(found[2])

	return write, read, true
}

// ParseLastAck returns the last epoch in a log, which has lines "E <n>".
func ParseLastAck(text string) int {
	last := 0

	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)

		if len(fields) != 2 || fields[0] != "E" {
			continue
		}

		if epoch, err := strconv.Atoi(fields[1]); err == nil {
			last = epoch
		}
	}

	return last
}

var handlesRE = regexp.MustCompile(`HANDLES (\d+)`)

// ParseHandles returns the number of handles printed by "fsx handles", or -1 if there isn't one.
func ParseHandles(out string) int {
	m := handlesRE.FindStringSubmatch(out)

	if m == nil {
		return -1
	}

	n, _ := strconv.Atoi(m[1])

	return n
}
