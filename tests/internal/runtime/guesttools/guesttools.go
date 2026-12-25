// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package guesttools builds command lines for the suite's own guest tools
// (tests/guest: blktest.exe, fsx.exe, ejector.exe) and reads their output.
package guesttools

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// GetVolumeDevice is the device path of WinLUKS volume n (for raw I/O).
func GetVolumeDevice(n int) string {
	return fmt.Sprintf(`\\?\GLOBALROOT\Device\WinLuksVolume%d`, n)
}

// BlkRun is a "blktest run": epochs of random non-overlapping writes (generation e in epoch
// e), concurrent read checks, optional TRIMs, a flush per epoch and an acknowledgement log.
type BlkRun struct {
	Device     string
	Seed       uint64
	Epochs     int
	IOs        int
	Threads    int
	MaxSectors int
	Trims      int
	AckLog     string // "" = none
	MapOut     string // final generation map, "" = none
	// Flags: --verify-start, --verify-end, --fresh, --no-flush
	Flags []string
}

// DefaultVerify checks the device against generation 0 first and the model at the end.
var DefaultVerify = []string{"--verify-start", "--verify-end"}

// Args are the tool's arguments (after the executable).
func (b BlkRun) Args() string {
	return fmt.Sprintf("run %s %d %d %d %d %d %d %s %s %s",
		b.Device, b.Seed, b.Epochs, b.IOs, b.Threads, b.MaxSectors, b.Trims,
		cmp.Or(b.AckLog, "-"), cmp.Or(b.MapOut, "-"), strings.Join(b.Flags, " "))
}

// PSArgs quotes the device for PowerShell's call operator.
func (b BlkRun) PSArgs() string {
	return strings.Replace(b.Args(), b.Device, "'"+b.Device+"'", 1)
}

// Passed reports whether a blktest run finished cleanly (with the verifications it asked for).
func (b BlkRun) Passed(out string) bool {
	if !strings.Contains(out, "BLKTEST_OK") {
		return false
	}

	if slices.Contains(b.Flags, "--verify-start") && !strings.Contains(out, "VERIFY start: ok") {
		return false
	}

	return !slices.Contains(b.Flags, "--verify-end") || strings.Contains(out, "VERIFY end: ok")
}

// RegionArgs is "blktest region": write or check one byte range at a generation.
func RegionArgs(dev string, seed uint64, gen int, verb string, off, length int64) string {
	return fmt.Sprintf("region '%s' %d %d %s %d %d", dev, seed, gen, verb, off, length)
}

// EdgeArgs is "blktest edge": bounds, alignment, odd buffers, big transfers.
func EdgeArgs(dev string) string {
	return fmt.Sprintf("edge '%s'", dev)
}

// BenchArgs is "blktest bench".
func BenchArgs(dev string, mib, blockKiB, depth int, random bool) string {
	s := fmt.Sprintf("bench '%s' %d %d %d", dev, mib, blockKiB, depth)

	if random {
		s += " random"
	}

	return s
}

var benchRE = regexp.MustCompile(`write (\d+) MB/s, read (\d+) MB/s`)

// ParseBench parses a bench's write and read speed (MB/s).
func ParseBench(out string) (int, int, bool) {
	found := benchRE.FindStringSubmatch(out)

	if found == nil {
		return 0, 0, false
	}

	write, _ := strconv.Atoi(found[1])
	read, _ := strconv.Atoi(found[2])

	return write, read, true
}

// ParseLastAck returns the last epoch an acknowledgement log ("E <n>" lines) acknowledged.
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

// ParseHandles parses "fsx handles" (-1 if it printed no count).
func ParseHandles(out string) int {
	m := handlesRE.FindStringSubmatch(out)

	if m == nil {
		return -1
	}

	n, _ := strconv.Atoi(m[1])

	return n
}
