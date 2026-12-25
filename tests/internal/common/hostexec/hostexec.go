// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package hostexec runs host programs (cryptsetup, mkntfs, 7z, ...) with a timeout.
package hostexec

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
)

// Result is what a finished program left behind.
type Result struct {
	Code   int
	Stdout []byte
	Stderr []byte
}

// Output is stdout and stderr together, as text.
func (r Result) Output() string {
	return string(r.Stdout) + string(r.Stderr)
}

// DefaultTimeout bounds every host command unless the caller says otherwise.
const DefaultTimeout = 30 * time.Minute

// Run runs argv with stdin (may be nil) and returns its result; a non-zero exit is not an error.
func Run(stdin []byte, timeout time.Duration, argv ...string) (Result, error) {
	timeout = cmp.Or(timeout, DefaultTimeout)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)

	defer cancel()

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}

	err := cmd.Run()
	result := Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}

	if ctx.Err() != nil && err != nil {
		return result, fmt.Errorf("%s: timed out after %s", argv[0], timeout)
	}

	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		result.Code = exit.ExitCode()

		return result, nil
	}

	if err != nil {
		return result, fmt.Errorf("%s: %w", argv[0], err)
	}

	return result, nil
}

// Must runs argv and fails unless it exits with 0.
func Must(stdin []byte, argv ...string) (Result, error) {
	r, err := Run(stdin, 0, argv...)

	if err != nil {
		return r, err
	}

	if r.Code != 0 {
		return r, fmt.Errorf("%s failed (%d): %s%s", strings.Join(argv, " "), r.Code, string(r.Stderr),
			report.Tail(string(r.Stdout), 2000))
	}

	return r, nil
}
