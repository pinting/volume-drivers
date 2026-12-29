// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command wlqueue runs all of the integration tests in the VM, one part after another, for as many
// rounds as possible.
//
//	wlqueue start   start it in the background (does nothing if it's already running)
//	wlqueue stop    stop it; the current test starts from the beginning next time
//	wlqueue run     run it in the foreground
//	wlqueue state   print the progress of the current round
//	wlqueue hours   print the total hours of testing, for all rounds with logs in here
//
// Each line of tests/queue.txt is a part. The logs are in the directory logs of WLTEST_WORK (.env).
// The log of a part is <part>.log, and once it has passed there's also a <part>.ok. If a part is
// started again, it skips those tests that passed according to its log. But if one of the drivers
// has changed since then, it runs all of them again with a different seed. Tests that have failed
// are repeated once at the end of the round. If everything has passed, the logs are moved to
// round-<date> and the next round begins. If there were failures the queue stops, so that somebody
// can have a look at them.
package main

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"

	"volume-drivers.test/internal/common/dotenv"
	"volume-drivers.test/internal/harness"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: wlqueue start|stop|run|state|hours")
		os.Exit(2)
	}

	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "wlqueue:", err)
		os.Exit(1)
	}
}

func run(command string) error {
	if err := dotenv.Load(); err != nil {
		return err
	}

	exe, err := os.Executable()

	if err != nil {
		return err
	}

	root := filepath.Dir(filepath.Dir(exe)) // the directory containing build/wlqueue
	q := queue{root: root, logs: filepath.Join(cmp.Or(os.Getenv("WLTEST_WORK"), harness.DefaultWorkDir), "logs")}

	if err := os.MkdirAll(q.logs, 0o755); err != nil {
		return err
	}

	switch command {
	case "start":
		return q.start(exe)
	case "stop":
		return q.stop()
	case "run":
		return q.run()
	case "state":
		return q.printState()
	case "hours":
		fmt.Printf("%.1f\n", q.countHours())

		return nil
	default:
		return fmt.Errorf("unknown command %q", command)
	}
}
