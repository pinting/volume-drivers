// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package report writes the log of a test run, with one timestamped line per event.
package report

import (
	"fmt"
	"os"
	"sync"
	"time"
)

var mu sync.Mutex

// Logf prints a timestamped line to standard output.
func Logf(format string, args ...any) {
	mu.Lock()
	defer mu.Unlock()

	fmt.Fprintf(os.Stdout, "%s %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

// Tail returns up to the last n bytes of s, for quoting long output in error messages.
func Tail(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return s[len(s)-n:]
}

// Head returns up to the first n bytes of s.
func Head(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return s[:n]
}
