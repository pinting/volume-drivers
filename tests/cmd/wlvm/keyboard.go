// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"fmt"
	"time"
	"unicode"

	"volume-drivers.test/internal/runtime/qmp"
	"volume-drivers.test/internal/runtime/vm"
)

// QEMU's names for the punctuation keys on a US keyboard, with and without shift.
var (
	plainKeys = map[rune]string{
		' ':  "spc",
		'\n': "ret",
		'\t': "tab",
		'-':  "minus",
		'=':  "equal",
		'[':  "bracket_left",
		']':  "bracket_right",
		';':  "semicolon",
		'\'': "apostrophe",
		',':  "comma",
		'.':  "dot",
		'/':  "slash",
		'\\': "backslash",
		'`':  "grave_accent",
	}

	shiftedKeys = map[rune]string{
		'_': "minus",
		'+': "equal",
		'{': "bracket_left",
		'}': "bracket_right",
		':': "semicolon",
		'"': "apostrophe",
		'<': "comma",
		'>': "dot",
		'?': "slash",
		'|': "backslash",
		'~': "grave_accent",
		'!': "1",
		'@': "2",
		'#': "3",
		'$': "4",
		'%': "5",
		'^': "6",
		'&': "7",
		'*': "8",
		'(': "9",
		')': "0",
	}
)

// pressKeys presses several keys at the same time.
func pressKeys(m *vm.Machine, codes []string) error {
	var keys []map[string]string

	for _, code := range codes {
		keys = append(keys, map[string]string{"type": "qcode", "data": code})
	}

	return m.QMP("send-key", qmp.Args{"keys": keys}, nil)
}

func typeText(m *vm.Machine, args []string) error {
	for _, char := range args[0] {
		keys, err := findKeys(char)

		if err != nil {
			return err
		}

		if err := pressKeys(m, keys); err != nil {
			return err
		}

		time.Sleep(30 * time.Millisecond)
	}

	return nil
}

func findKeys(char rune) ([]string, error) {
	if char >= 'a' && char <= 'z' || char >= '0' && char <= '9' {
		return []string{string(char)}, nil
	}

	if char >= 'A' && char <= 'Z' {
		return []string{"shift", string(unicode.ToLower(char))}, nil
	}

	if key, ok := plainKeys[char]; ok {
		return []string{key}, nil
	}

	if key, ok := shiftedKeys[char]; ok {
		return []string{"shift", key}, nil
	}

	return nil, fmt.Errorf("can't type %q", char)
}
