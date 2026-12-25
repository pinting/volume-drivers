// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"debug/pe"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var ourAddress = regexp.MustCompile(`\b(btrfs|winext4|winluks)\+(?:0x)?([0-9a-f]{2,8})\b`)

// function is one of a driver's.
type function struct {
	at   uint32 // from the start of the image
	name string
}

// functions reads the symbol table that MinGW leaves in a driver; nothing if there's none.
func functions(file string) (found []function) {
	f, err := pe.Open(file)

	if err != nil {
		return nil
	}

	defer f.Close()

	for _, s := range f.Symbols {
		if s.SectionNumber < 1 || int(s.SectionNumber) > len(f.Sections) || strings.HasPrefix(s.Name, ".") {
			continue
		}

		if sec := f.Sections[s.SectionNumber-1]; sec.Name == ".text" || sec.Name == "PAGE" || sec.Name == "INIT" {
			found = append(found, function{at: sec.VirtualAddress + s.Value, name: s.Name})
		}
	}

	sort.SliceStable(found, func(i, j int) bool { return found[i].at < found[j].at })

	return found
}

// nameOurs puts the functions' names where the debugger, which can't read our drivers' symbols, has written an offset in
// one of them: "btrfs+0x35f27" becomes "btrfs!set_information+0x17".
func nameOurs(analysis, dist string) string {
	files := map[string]string{"btrfs": "btrfs/btrfs.sys", "winext4": "ext4/winext4.sys", "winluks": "luks/winluks.sys"}
	known := map[string][]function{}

	return ourAddress.ReplaceAllStringFunc(analysis, func(s string) string {
		m := ourAddress.FindStringSubmatch(s)

		if _, ok := known[m[1]]; !ok {
			known[m[1]] = functions(filepath.Join(dist, files[m[1]]))
		}

		at, _ := strconv.ParseUint(m[2], 16, 32)
		fs := known[m[1]]
		i := sort.Search(len(fs), func(i int) bool { return uint64(fs[i].at) > at })

		if i == 0 {
			return s
		}

		return fmt.Sprintf("%s!%s+0x%x", m[1], fs[i-1].name, at-uint64(fs[i-1].at))
	})
}
