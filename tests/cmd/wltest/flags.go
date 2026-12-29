// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
)

type config struct {
	enc        string
	fs         string
	only       string
	skip       string
	keepGoing  bool
	verifier   bool
	desktop    bool
	oneWindows bool
	keep       bool
	seed       uint64
	root       string
	work       string
	ram        string
}

func showUsage() {
	fmt.Fprintf(os.Stderr, "usage: wltest list|run|install [flags]\n\n")
	flag.PrintDefaults()
}

func parseFlags(command string, args []string) config {
	var cfg config

	flags := flag.NewFlagSet(command, flag.ExitOnError)
	flags.Usage = showUsage
	layers := strings.Join(enc.ListNames(), ", ")
	systems := strings.Join(fs.ListNames(), ", ")

	flags.StringVar(&cfg.enc, "enc", "luks", "encryption/block layers ("+layers+", or all)")
	flags.StringVar(&cfg.fs, "fs", "none,ntfs", "file systems (none = raw block/encryption only, "+systems+", or all)")
	flags.StringVar(&cfg.only, "only", "", "run only these tests (IDs, names, or instance names, comma-separated)")
	flags.StringVar(&cfg.skip, "skip", "", "exclude these tests")
	flags.BoolVar(&cfg.keepGoing, "keep-going", false, "continue after a test failure")
	flags.BoolVar(&cfg.verifier, "verifier", false,
		"run under Driver Verifier, then the tests for which it makes allocations fail")

	flags.BoolVar(&cfg.desktop, "desktop", false,
		"on a Windows with its desktop, Defender and the search index, as users have it")

	flags.BoolVar(&cfg.oneWindows, "one-windows", false,
		"run the tests one after the other in the same Windows, instead of each in a new one")

	flags.BoolVar(&cfg.keep, "keep", false, "leave the VM running at the end")
	flags.Uint64Var(&cfg.seed, "seed", 20261202, "base seed for generated test data")
	flags.StringVar(&cfg.root, "root", "", "repository root (default: auto-detected from cwd)")
	flags.StringVar(&cfg.work, "work", os.Getenv("WLTEST_WORK"),
		"scratch directory for hot-plugged test disk images and logs (default: "+harness.DefaultWorkDir+"; env: WLTEST_WORK)")

	flags.StringVar(&cfg.ram, "ram", os.Getenv("WLTEST_RAM"),
		"directory for what Windows writes to its disk (default: "+vm.DefaultRAM+"; env: WLTEST_RAM)")

	flag.CommandLine = flags
	_ = flags.Parse(args)

	return cfg
}

// selection works out which encryption layers and filesystems to test from the flags.
func (cfg config) selection() (harness.Selection, error) {
	selected := harness.Selection{
		Only: splitList(cfg.only),
		Skip: splitList(cfg.skip),
	}

	for _, name := range splitList(cfg.enc) {
		layers, err := findLayers(name)

		if err != nil {
			return selected, err
		}

		selected.Encs = append(selected.Encs, layers...)
	}

	for _, name := range splitList(cfg.fs) {
		if name == "none" {
			selected.IncludeRaw = true

			continue
		}

		systems, err := findFileSystems(name)

		if err != nil {
			return selected, err
		}

		selected.FS = append(selected.FS, systems...)
	}

	// the list might contain both "all" and a name
	slices.SortStableFunc(selected.Encs, func(a, b enc.Layer) int { return strings.Compare(a.Name(), b.Name()) })
	slices.SortStableFunc(selected.FS, func(a, b fs.FileSystem) int { return strings.Compare(a.Name(), b.Name()) })

	selected.Encs = slices.CompactFunc(selected.Encs, func(a, b enc.Layer) bool { return a.Name() == b.Name() })
	selected.FS = slices.CompactFunc(selected.FS, func(a, b fs.FileSystem) bool { return a.Name() == b.Name() })

	return selected, selected.Check()
}

func findLayers(name string) ([]enc.Layer, error) {
	if name == "all" {
		return enc.List(), nil
	}

	layer, err := enc.Lookup(name)

	return []enc.Layer{layer}, err
}

func findFileSystems(name string) ([]fs.FileSystem, error) {
	if name == "all" {
		return fs.List(), nil
	}

	system, err := fs.Lookup(name)

	return []fs.FileSystem{system}, err
}

func splitList(text string) []string {
	var list []string

	for _, part := range strings.Split(text, ",") {
		if part = strings.TrimSpace(part); part != "" {
			list = append(list, part)
		}
	}

	return list
}

// findRoot returns the repository containing the current directory.
func findRoot() (string, error) {
	dir, err := os.Getwd()

	if err != nil {
		return "", err
	}

	for {
		if info, err := os.Stat(filepath.Join(dir, "vm")); err == nil && info.IsDir() {
			return dir, nil
		}

		parent := filepath.Dir(dir)

		if parent == dir {
			return "", errors.New("not inside the repository (no vm/ directory found above cwd); use --root")
		}

		dir = parent
	}
}
