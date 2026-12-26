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
	"fmt"
	"os"
	"strings"

	"volume-drivers.test/internal/common/dotenv"
	"volume-drivers.test/internal/harness"

	_ "volume-drivers.test/internal/targets/fs/btrfs"
	_ "volume-drivers.test/internal/targets/fs/exfat"
	_ "volume-drivers.test/internal/targets/fs/ext4"
	_ "volume-drivers.test/internal/targets/fs/ntfs"
	_ "volume-drivers.test/suites/btrfs"
	_ "volume-drivers.test/suites/ext4"
	_ "volume-drivers.test/suites/fs"
	_ "volume-drivers.test/suites/luks"
)

// Exit codes; see also exitStopped.
const (
	exitFailed = 1 // tests did
	exitError  = 2
	exitUnable = 4 // the host lacks something that every test needs
)

func main() {
	if len(os.Args) < 2 || strings.HasPrefix(os.Args[1], "-") {
		showUsage()
		os.Exit(exitError)
	}

	if err := dotenv.Load(); err != nil {
		fmt.Fprintln(os.Stderr, "wltest:", err)
		os.Exit(exitError)
	}

	code, err := run(os.Args[1], parseFlags(os.Args[1], os.Args[2:]))

	if err != nil {
		fmt.Fprintln(os.Stderr, "wltest:", err)
	}

	os.Exit(code)
}

func run(command string, cfg config) (int, error) {
	selected, err := cfg.selection()

	if err != nil {
		return exitError, err
	}

	if command == "list" {
		printList(selected, cfg.verifier)

		return 0, nil
	}

	if command != "run" && command != "install" {
		return exitError, fmt.Errorf("unknown command %q", command)
	}

	env, err := createEnv(cfg)

	if err != nil {
		return exitUnable, err
	}

	if command == "install" {
		return install(env, selected, cfg)
	}

	return runTests(env, selected, cfg)
}

func createEnv(cfg config) (*harness.Env, error) {
	root := cfg.root

	if root == "" {
		found, err := findRoot()

		if err != nil {
			return nil, err
		}

		root = found
	}

	env, err := harness.NewEnv(root, cfg.work, cfg.ram, cfg.seed)

	if err != nil {
		return nil, err
	}

	env.OneWindows = cfg.oneWindows

	return env, nil
}

// install leaves a VM running with the drivers that were built.
func install(env *harness.Env, selected harness.Selection, cfg config) (int, error) {
	profile := harness.Profile{Desktop: cfg.desktop}

	if cfg.verifier {
		profile.Verify = selected.VerifierDrivers()
	}

	if err := env.Use(profile); err != nil {
		return exitError, err
	}

	return 0, nil
}
