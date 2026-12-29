// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"cmp"
	"debug/pe"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

var ourAddress = regexp.MustCompile(`\b(btrfs|winext4|winluks)\+(?:0x)?([0-9a-f]{2,8})\b`)

// function is a function in a driver.
type function struct {
	at   uint32 // offset from the start of the image
	name string
}

// readFunctions reads the symbol table that MinGW adds to a driver. It returns nil if there isn't
// one.
func readFunctions(path string) []function {
	file, err := pe.Open(path)

	if err != nil {
		return nil
	}

	defer file.Close()

	var functions []function

	for _, symbol := range file.Symbols {
		if symbol.SectionNumber < 1 || int(symbol.SectionNumber) > len(file.Sections) || strings.HasPrefix(symbol.Name, ".") {
			continue
		}

		section := file.Sections[symbol.SectionNumber-1]

		if slices.Contains([]string{".text", "PAGE", "INIT"}, section.Name) {
			functions = append(functions, function{at: section.VirtualAddress + symbol.Value, name: symbol.Name})
		}
	}

	slices.SortStableFunc(functions, func(a, b function) int { return cmp.Compare(a.at, b.at) })

	return functions
}

// driverFiles maps the debugger's names for the drivers to their paths in dist.
var driverFiles = map[string]string{
	"btrfs":   "btrfs/btrfs.sys",
	"winext4": "ext4/winext4.sys",
	"winluks": "luks/winluks.sys",
}

// nameFunctions adds the names of functions to the debugger's output, as it can't read our drivers'
// symbols and only prints offsets. For example, "btrfs+0x35f27" becomes
// "btrfs!set_information+0x17".
func nameFunctions(analysis, dist string) string {
	functions := map[string][]function{}

	for _, address := range ourAddress.FindAllStringSubmatch(analysis, -1) {
		if driver := address[1]; functions[driver] == nil {
			functions[driver] = readFunctions(filepath.Join(dist, driverFiles[driver]))
		}
	}

	return ourAddress.ReplaceAllStringFunc(analysis, func(text string) string {
		address := ourAddress.FindStringSubmatch(text)
		offset, _ := strconv.ParseUint(address[2], 16, 32)
		known := functions[address[1]]
		next := sort.Search(len(known), func(i int) bool { return uint64(known[i].at) > offset })

		if next == 0 {
			return text
		}

		found := known[next-1]

		return fmt.Sprintf("%s!%s+0x%x", address[1], found.name, offset-uint64(found.at))
	})
}
