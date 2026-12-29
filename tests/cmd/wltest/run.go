// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

// exitStopped is the exit code if the host has run out of room.
const exitStopped = 3

// runTests runs the selected tests and returns the exit code.
func runTests(env *harness.Env, selected harness.Selection, cfg config) (int, error) {
	stopWhenInterrupted(env)

	// collect garbage more often, as the host doesn't have much memory
	debug.SetGCPercent(50)
	debug.SetMemoryLimit(1 << 30)

	report.Logf("seed %d", cfg.seed)

	started := time.Now()
	results, err := runPasses(env, selected, cfg)

	if !cfg.keep {
		err = errors.Join(err, env.VM.Stop())
	}

	bad := harness.Summary(results, started)

	if err != nil {
		return exitError, err
	}

	if env.Stopped != nil {
		fmt.Fprintln(os.Stderr, "wltest: stopped:", env.Stopped)

		return exitStopped, nil
	}

	if bad > 0 {
		return exitFailed, nil
	}

	return 0, nil
}

func stopWhenInterrupted(env *harness.Env) {
	interrupted := make(chan os.Signal, 1)

	signal.Notify(interrupted, syscall.SIGTERM, syscall.SIGINT)

	go func() {
		report.Logf("%v: ending the VM", <-interrupted)

		_ = env.Interrupt()

		os.Exit(130)
	}()
}

// runPasses runs the tests once. With Driver Verifier, it then runs those that make allocations
// fail as well.
func runPasses(env *harness.Env, selected harness.Selection, cfg config) ([]harness.Result, error) {
	profile := harness.Profile{Desktop: cfg.desktop}
	opts := harness.Options{KeepGoing: cfg.keepGoing}

	if !cfg.verifier {
		return runPass(env, selected, profile, opts, nil)
	}

	opts.Label = "+verifier"
	profile.Verify = selected.VerifierDrivers()

	if len(profile.Verify) == 0 {
		return nil, errors.New("--verifier: none of our drivers is under test")
	}

	results, err := runPass(env, selected, profile, opts, nil)

	if err != nil || env.Stopped != nil {
		return results, err
	}

	if !cfg.keepGoing && slices.ContainsFunc(results, func(r harness.Result) bool { return r.Status != "PASS" }) {
		return results, nil
	}

	profile.LowResources = true

	return runPass(env, selected, profile, opts, results)
}

// runPass runs the tests and adds the results to those of the previous pass.
func runPass(env *harness.Env, selected harness.Selection, profile harness.Profile, opts harness.Options,
	results []harness.Result) ([]harness.Result, error) {
	instances, skipped := selected.Expand(profile.LowResources)

	for _, skip := range skipped {
		report.Logf("skipping %s: %s", skip.Instance.Name(), skip.Why)
	}

	env.Profile = profile

	return env.RunInstances(instances, opts, results)
}
