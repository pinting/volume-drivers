// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command wltest runs the volume-drivers integration test suite in the Windows test VM.
//
//	wltest list   [selection]          print what a selection would run or skip
//	wltest run    [selection] [flags]  deploy builds into the VM and run selected tests
//	wltest deploy                      copy built drivers/tools into the VM and install them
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
	"path/filepath"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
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
	fmt.Fprintf(os.Stderr, "usage: wltest list|run|deploy [flags]\n\n")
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
	noDeploy            bool
	seed                uint64
	root                string
	work                string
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
	fl.BoolVar(&cfg.verifier, "verifier", false, "run under Driver Verifier (non-reboot tests), then low-resources fault-injection pass")
	fl.BoolVar(&cfg.noDeploy, "no-deploy", false, "skip deploying builds into the VM")
	fl.Uint64Var(&cfg.seed, "seed", 20261202, "base seed for generated test data")
	fl.StringVar(&cfg.root, "root", "", "repository root (default: auto-detected from cwd)")
	fl.StringVar(&cfg.work, "work", os.Getenv("WLTEST_WORK"), "scratch directory for hot-plugged test disk images and logs (default: "+harness.DefaultWorkDir+"; env: WLTEST_WORK)")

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
	case "run", "deploy":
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
	env, err := harness.NewEnv(root, cfg.work, cfg.seed)
	if err != nil {
		fatalf("%v", err)
	}
	env.Tested = sel.FS
	report.Logf("test work dir: %s [%s]", env.Work, harness.WorkBacking(env.Work))
	if err := env.VM.Start(); err != nil {
		fatalf("starting VM: %v", err)
	}
	if err := env.VM.DetachAll(); err != nil {
		// a disk left by a run that ended in a crash: Windows still has it, and QEMU's unplug of an NVMe disk
		// waits for the guest; a reboot lets it go
		report.Logf("detaching stale disks: %v; rebooting Windows to let them go", err)
		if err := env.VM.Reboot(15 * time.Minute); err != nil {
			fatalf("rebooting to detach stale disks: %v", err)
		}
		if err := env.VM.DetachAll(); err != nil {
			fatalf("detaching stale disks: %v", err)
		}
	}
	if err := env.ResetVerifier(); err != nil {
		fatalf("%v", err)
	}
	if cmd == "deploy" || !cfg.noDeploy {
		out, err := env.Deploy()
		if err != nil {
			fatalf("deploy: %v", err)
		}
		report.Logf("%s", strings.TrimSpace(out))
	}
	if cmd == "deploy" {
		return
	}

	started := time.Now()
	opts := harness.Options{KeepGoing: cfg.keepGoing}
	var results []harness.Result
	if cfg.verifier {
		results = runUnderVerifier(env, sel, opts)
	} else {
		insts, skipped := sel.Expand(false)
		logSkipped(skipped)
		results = env.RunInstances(insts, opts, nil)
	}
	if harness.Summary(results, started) > 0 {
		os.Exit(1)
	}
}

func runUnderVerifier(env *harness.Env, sel harness.Selection, opts harness.Options) []harness.Result {
	insts, skipped := sel.Expand(false)
	var runnable []harness.Instance
	for _, inst := range insts {
		if inst.Test.Reboots {
			skipped = append(skipped, harness.Skipped{
				Instance: inst,
				Why:      "reboots the guest (Driver Verifier settings would have to survive it)",
			})
			continue
		}
		runnable = append(runnable, inst)
	}
	logSkipped(skipped)

	drivers := sel.VerifierDrivers()
	if len(drivers) == 0 {
		fatalf("verifier: selected --enc / --fs have no custom kernel drivers to verify")
	}

	// Standard flags + I/O verification + deadlock detection + DMA + security checks.
	if err := env.Verifier(true, "0x209BB", "", drivers...); err != nil {
		fatalf("verifier: %v", err)
	}
	opts.Label = "+verifier"
	results := env.RunInstances(runnable, opts, nil)

	// Randomized low-resources fault-injection pass.
	low, lowSkipped := sel.Expand(true)
	logSkipped(lowSkipped)
	if len(low) > 0 {
		if err := env.Verifier(true, "0x209BF", `200 '""' '""' 1`, drivers...); err != nil {
			fatalf("verifier low-resources: %v", err)
		}
		results = env.RunInstances(low, opts, results)
	}
	if err := env.Verifier(false, "", ""); err != nil {
		fatalf("resetting verifier: %v", err)
	}
	return results
}

func logSkipped(skipped []harness.Skipped) {
	for _, s := range skipped {
		report.Logf("skipping %s: %s", s.Instance.Name(), s.Why)
	}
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
