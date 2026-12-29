// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"volume-drivers.test/internal/common/report"
)

// The possible results of a test.
const (
	statusPass  = "PASS"
	statusFail  = "FAIL"
	statusError = "ERROR"
)

// Result is the result of a test instance.
type Result struct {
	Test    string `json:"test"`
	Layer   string `json:"layer"`
	FS      string `json:"fs,omitempty"`
	Enc     string `json:"enc,omitempty"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Seconds int    `json:"seconds"`
	WorkMiB int    `json:"work_mib"` // peak disk space used by the test
	Message string `json:"message,omitempty"`
}

func (e *Env) saveResults(results []Result) {
	data, err := json.MarshalIndent(results, "", "  ")

	if err == nil {
		err = os.WriteFile(filepath.Join(e.Work, "results.json"), data, 0o644)
	}

	if err != nil {
		report.Logf("failed to save the results: %v", err)
	}
}

// Summary logs a table of all results, and returns the number of tests that haven't passed.
func Summary(results []Result, started time.Time) int {
	report.Logf("===== summary")

	bad := 0

	for _, r := range results {
		report.Logf("%-24s %-5s %5d s %6d MiB  %s", r.Test, r.Status, r.Seconds, r.WorkMiB, report.Head(r.Title, 120))
	}

	for _, r := range results {
		if r.Status == statusPass {
			continue
		}

		bad++

		if r.Message != "" {
			report.Logf("%s: %s", r.Test, report.Tail(r.Message, 3000))
		}
	}

	report.Logf("%d/%d passed in %.0f min", len(results)-bad, len(results), time.Since(started).Minutes())

	return bad
}
