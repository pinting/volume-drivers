// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command wlqueue runs all the integration tests in the VM, part by part and round after round.
//
//	wlqueue start   run in the background (nothing if it runs already)
//	wlqueue stop    stop it; the running test starts over next time
//	wlqueue run     run in the foreground
//	wlqueue state   print how the round is going
//	wlqueue hours   hours of tests done, in all rounds whose logs are here
//
// The parts are the lines of tests/queue.txt. The logs are in the folder logs of WLTEST_WORK (.env): a part's is
// <part>.log; one that passed has a <part>.ok. A part that is started again skips the tests its log says passed, unless a driver
// changed since: then all of it runs again, with another seed. What failed gets one more try at the end of the round;
// after a round in which everything passed the logs move to round-<date>, and the next
// one starts. After a round with failures the queue stops, for somebody to look at them.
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

	root := filepath.Dir(filepath.Dir(exe)) // of build/wlqueue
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
