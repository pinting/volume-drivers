// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"encoding/binary"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"volume-drivers.test/internal/runtime/qmp"
)

const (
	kernelSpace   = 0xffff800000000000
	deviceObject  = 3 // types of kernel objects
	driverObject  = 4
	maxDevices    = 8   // per stack
	maxDriverName = 128 // in bytes
)

var memoryWord = regexp.MustCompile(`\b0x([0-9a-f]{16})\b`)

// describeCrash returns the bugcheck reported by Windows, or "" if there wasn't one. If Windows
// crashes while shutting down it doesn't write a dump, but QEMU still has the memory at that point.
// So this describes the devices that the parameters refer to.
func (q *qemu) describeCrash() string {
	s := q.readState()
	crash := s.crash

	for _, parameter := range s.parameters {
		if stack := q.describeDevices(parameter); stack != "" {
			crash += fmt.Sprintf("; %x is %s", parameter, stack)
		}
	}

	return crash
}

// describeDevices describes a device and those attached above it. It returns "" if there's no
// device at this address.
func (q *qemu) describeDevices(address uint64) string {
	var devices []string

	for address >= kernelSpace && len(devices) < maxDevices {
		words := q.readMemory(address, 10)

		if len(words) < 10 || words[0]&0xffff != deviceObject {
			break
		}

		devices = append(devices, fmt.Sprintf("a device of %s (type %#x, stack size %d, flags %#x, %d references)",
			q.readDriverName(words[1]), uint32(words[9]), int8(words[9]>>32), uint32(words[6]), int32(words[0]>>32)))

		address = words[3]
	}

	return strings.Join(devices, ", below ")
}

func (q *qemu) readDriverName(address uint64) string {
	words := q.readMemory(address, 9)

	if len(words) < 9 || words[0]&0xffff != driverObject {
		return "no driver"
	}

	length := min(int(words[7]&0xffff), maxDriverName)
	name := []byte{}

	for _, word := range q.readMemory(words[8], (length+7)/8) {
		name = binary.LittleEndian.AppendUint64(name, word)
	}

	letters := make([]uint16, min(length, len(name))/2)

	for i := range letters {
		letters[i] = binary.LittleEndian.Uint16(name[2*i:])
	}

	return string(utf16.Decode(letters))
}

// readMemory reads 64-bit words of the guest's kernel memory. It returns fewer if some have been
// paged out.
func (q *qemu) readMemory(address uint64, count int) []uint64 {
	var out string

	if address < kernelSpace || count == 0 {
		return nil
	}

	command := fmt.Sprintf("x /%dgx %#x", count, address)

	if q.mon.Call("human-monitor-command", qmp.Args{"command-line": command}, &out) != nil {
		return nil
	}

	return parseMemory(out)
}

func parseMemory(text string) []uint64 {
	var words []uint64

	for _, found := range memoryWord.FindAllStringSubmatch(text, -1) {
		word, _ := strconv.ParseUint(found[1], 16, 64)
		words = append(words, word)
	}

	return words
}
