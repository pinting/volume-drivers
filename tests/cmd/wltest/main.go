// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command wltest runs the volume-drivers integration test suite in the Windows test VM.
//
//	wltest list   [selection]          print what a selection would run or skip
//	wltest run    [selection] [flags]  boot the VM with the drivers that were built, and run selected tests
//	wltest install                     boot the VM with them and leave it running (build/wlvm works on it)
//
// Orthogonal selection (any encryption layer x any file system):
//
//	--enc none,luks          encryption/block layers to test
//	--fs  none,ntfs,exfat,ext4,btrfs  file systems to test ("none" = raw block / pure encryption tests, "all" = every FS)
//	--only L3,F2[ext4@none]  run only matching test IDs, names, or instance names (--skip excludes)
//
// Examples:
//
//	Pure encryption driver (no FS):  wltest run --enc luks --fs none
//	Ext4 driver without encryption:  wltest run --enc none --fs ext4
//	Ext4 stacked on WinLUKS:         wltest run --enc luks --fs ext4
//	Full matrix:                     wltest list --enc none,luks --fs none,all
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"

	_ "volume-drivers.test/internal/targets/fs/btrfs"
	_ "volume-drivers.test/internal/targets/fs/exfat"
	_ "volume-drivers.test/internal/targets/fs/ext4"
	_ "volume-drivers.test/internal/targets/fs/ntfs"

	_ "volume-drivers.test/suites/btrfs"
	_ "volume-drivers.test/suites/ext4"
	_ "volume-drivers.test/suites/fs"
	_ "volume-drivers.test/suites/luks"
)

func usage() {
	fmt.Fprintf(os.Stderr, "usage: wltest list|run|install [flags]\n\n")
	flag.PrintDefaults()
}

func splitList(s string) []string {
	var out []string

	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}

	return out
}

func repoRoot() (string, error) {
	dir, err := os.Getwd()

	if err != nil {
		return "", err
	}

	for {
		if st, err := os.Stat(filepath.Join(dir, "vm")); err == nil && st.IsDir() {
			return dir, nil
		}

		parent := filepath.Dir(dir)

		if parent == dir {
			return "", errors.New("not inside the repository (no vm/ directory found above cwd); use --root")
		}

		dir = parent
	}
}

type config struct {
	enc, fs, only, skip string
	keepGoing           bool
	verifier            bool
	desktop             bool
	oneWindows          bool
	keep                bool
	seed                uint64
	root                string
	work                string
	ram                 string
}

func parseFlags(cmd string, args []string) config {
	fl := flag.NewFlagSet(cmd, flag.ExitOnError)
	fl.Usage = usage

	var cfg config

	fl.StringVar(&cfg.enc, "enc", "luks", "encryption/block layers ("+strings.Join(enc.Names(), ", ")+", or all)")
	fl.StringVar(&cfg.fs, "fs", "none,ntfs", "file systems (none = raw block/encryption only, "+strings.Join(fs.Names(), ", ")+", or all)")
	fl.StringVar(&cfg.only, "only", "", "run only these tests (IDs, names, or instance names, comma-separated)")
	fl.StringVar(&cfg.skip, "skip", "", "exclude these tests")
	fl.BoolVar(&cfg.keepGoing, "keep-going", false, "continue after a test failure")
	fl.BoolVar(&cfg.verifier, "verifier", false, "run under Driver Verifier, then the tests for which it makes allocations fail")
	fl.BoolVar(&cfg.desktop, "desktop", false, "on a Windows with its desktop, Defender and the search index, as users have it")
	fl.BoolVar(&cfg.oneWindows, "one-windows", false, "run the tests one after the other in the same Windows, instead of each in a new one")
	fl.BoolVar(&cfg.keep, "keep", false, "leave the VM running at the end")
	fl.Uint64Var(&cfg.seed, "seed", 20261202, "base seed for generated test data")
	fl.StringVar(&cfg.root, "root", "", "repository root (default: auto-detected from cwd)")
	fl.StringVar(&cfg.work, "work", os.Getenv("WLTEST_WORK"), "scratch directory for hot-plugged test disk images and logs (default: "+harness.DefaultWorkDir+"; env: WLTEST_WORK)")
	fl.StringVar(&cfg.ram, "ram", os.Getenv("WLTEST_RAM"), "directory in RAM for what Windows writes to its disk (default: "+vm.DefaultRAM+"; env: WLTEST_RAM)")

	flag.CommandLine = fl
	_ = fl.Parse(args)

	return cfg
}

// selection resolves the flags into the (encryption layers x file systems) to test.
func (cfg config) selection() (harness.Selection, error) {
	sel := harness.Selection{Only: splitList(cfg.only), Skip: splitList(cfg.skip)}

	for _, name := range splitList(cfg.enc) {
		layers := enc.All()

		if name != "all" {
			l, err := enc.Lookup(name)

			if err != nil {
				return sel, err
			}

			layers = []enc.Layer{l}
		}

		for _, l := range layers {
			if !slices.Contains(sel.Encs, l) {
				sel.Encs = append(sel.Encs, l)
			}
		}
	}

	for _, name := range splitList(cfg.fs) {
		if name == "none" {
			sel.IncludeRaw = true

			continue
		}

		systems := fs.All()

		if name != "all" {
			f, err := fs.Lookup(name)

			if err != nil {
				return sel, err
			}

			systems = []fs.FileSystem{f}
		}

		for _, f := range systems {
			if !slices.ContainsFunc(sel.FS, func(have fs.FileSystem) bool { return have.Name() == f.Name() }) {
				sel.FS = append(sel.FS, f)
			}
		}
	}

	return sel, sel.Check()
}

func main() {
	if len(os.Args) < 2 || strings.HasPrefix(os.Args[1], "-") {
		usage()
		os.Exit(2)
	}

	cmd := os.Args[1]
	cfg := parseFlags(cmd, os.Args[2:])
	sel, err := cfg.selection()

	if err != nil {
		fatalf("%v", err)
	}

	switch cmd {
	case "list":
		printList(sel, cfg.verifier)

		return
	case "run", "install":
	default:
		usage()
		os.Exit(2)
	}

	root := cfg.root

	if root == "" {
		root, err = repoRoot()

		if err != nil {
			fatalf("%v", err)
		}
	}

	env, err := harness.NewEnv(root, cfg.work, cfg.ram, cfg.seed)

	if err != nil {
		fatalf("%v", err)
	}

	env.OneWindows = cfg.oneWindows
	profile := harness.Profile{Desktop: cfg.desktop}

	if cmd == "install" {
		if cfg.verifier {
			profile.Verify = sel.VerifierDrivers()
		}

		if err := env.Use(profile); err != nil {
			fatalf("%v", err)
		}

		return
	}

	interrupted := make(chan os.Signal, 1)

	signal.Notify(interrupted, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		s := <-interrupted

		report.Logf("%v: ending the VM", s)

		_ = env.VM.Kill()

		os.Exit(130)
	}()

	// (the host's memory is short: rather collect garbage more often)
	debug.SetGCPercent(50)
	debug.SetMemoryLimit(1 << 30)

	report.Logf("seed %d", cfg.seed)

	started := time.Now()
	results, err := run(env, sel, profile, cfg)

	if !cfg.keep {
		err = errors.Join(err, env.VM.Stop())
	}

	bad := harness.Summary(results, started)

	if err != nil {
		fatalf("%v", err)
	}

	if env.Stopped != nil {
		fmt.Fprintln(os.Stderr, "wltest: stopped:", env.Stopped)
		os.Exit(exitStopped)
	}

	if bad > 0 {
		os.Exit(1)
	}
}

// exitStopped is the exit code of a run that the host had no room for any more.
const exitStopped = 3

func run(env *harness.Env, sel harness.Selection, profile harness.Profile, cfg config) (results []harness.Result, err error) {
	opts := harness.Options{KeepGoing: cfg.keepGoing}
	pass := func(lowResources bool) (err error) {
		insts, skipped := sel.Expand(lowResources)

		for _, s := range skipped {
			report.Logf("skipping %s: %s", s.Instance.Name(), s.Why)
		}

		profile.LowResources = lowResources
		env.Profile = profile
		results, err = env.RunInstances(insts, opts, results)

		return err
	}

	if !cfg.verifier {
		err = pass(false)

		return results, err
	}

	if profile.Verify = sel.VerifierDrivers(); len(profile.Verify) == 0 {
		return nil, errors.New("--verifier: none of our drivers is under test")
	}

	opts.Label = "+verifier"

	if err := pass(false); err != nil {
		return results, err
	}

	if env.Stopped != nil || !cfg.keepGoing && slices.ContainsFunc(results, func(r harness.Result) bool { return r.Status != "PASS" }) {
		return results, nil
	}

	err = pass(true)

	return results, err
}

func printList(sel harness.Selection, verifier bool) {
	insts, skipped := sel.Expand(false)
	low, lowSkipped := sel.Expand(true)

	if verifier {
		insts = append(insts, low...)
	}

	for _, inst := range insts {
		note := ""

		if inst.Test.Reboots {
			note = " (reboots)"
		}

		if inst.Test.LowResources {
			note = " (verifier low-resources pass)"
		}

		fmt.Printf("%-20s %-5s %s%s\n", inst.Name(), inst.LayerLabel(), inst.Test.Title, note)
	}

	for _, s := range append(skipped, lowSkipped...) {
		if s.Instance.Test.LowResources && !verifier {
			continue
		}

		fmt.Printf("%-20s skip  %s\n", s.Instance.Name(), s.Why)
	}

	if !verifier && len(low) > 0 {
		fmt.Printf("(+%d low-resources instance(s) with --verifier)\n", len(low))
	}
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "wltest: "+format+"\n", args...)
	os.Exit(2)
}
