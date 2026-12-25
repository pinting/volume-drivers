// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"slices"
	"strings"

	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
)

// Selection specifies which (Enc x FS) combinations and tests to run.
type Selection struct {
	Encs       []enc.Layer     // encryption/block layers (e.g. none, luks)
	FS         []fs.FileSystem // file systems for FS tests (ntfs, exfat, ext4, btrfs)
	IncludeRaw bool            // include RawBlock (fs = none) tests
	Only       []string        // filter by ID, Name, or Instance Name (empty = all)
	Skip       []string        // exclude by ID, Name, or Instance Name
}

// Skipped records an instance omitted from execution along with the reason.
type Skipped struct {
	Instance Instance
	Why      string
}

// VerifierDrivers returns the deduplicated list of kernel driver names to enable in
// Driver Verifier for the selected encryption layers and file systems.
func (s Selection) VerifierDrivers() []string {
	var drivers []string

	for _, layer := range s.Encs {
		drivers = appendDriver(drivers, layer.DriverName())
	}

	for _, fileSystem := range s.FS {
		drivers = appendDriver(drivers, fileSystem.DriverName())
	}

	return drivers
}

// Check returns an error for a pattern of Only or Skip that names no test at all: a typo would
// otherwise run nothing, or something that was meant to be left out.
func (s Selection) Check() error {
	instances := createAllInstances()

	for _, pattern := range slices.Concat(s.Only, s.Skip) {
		if !slices.ContainsFunc(instances, func(i Instance) bool { return matchesPattern(i, []string{pattern}) }) {
			return fmt.Errorf("no test is called %q (wltest list --enc all --fs none,all)", pattern)
		}
	}

	return nil
}

// Expand turns the selection into the instances to run, and those that are left out for a reason worth telling.
func (s Selection) Expand(lowResources bool) ([]Instance, []Skipped) {
	var run []Instance
	var skipped []Skipped

	for _, test := range Tests() {
		if test.LowResources != lowResources {
			continue
		}

		for _, inst := range s.createInstances(test) {
			if !s.wants(inst) {
				continue
			}

			if why := inst.findSkipReason(); why != "" {
				skipped = append(skipped, Skipped{Instance: inst, Why: why})
			} else {
				run = append(run, inst)
			}
		}
	}

	return run, skipped
}

// createInstances combines a test with the selected layers and file systems that it is about.
func (s Selection) createInstances(test *Test) []Instance {
	var instances []Instance

	if test.RawBlock {
		for _, layer := range s.Encs {
			if s.IncludeRaw && test.allowsLayer(layer) {
				instances = append(instances, Instance{Test: test, Enc: layer})
			}
		}

		return instances
	}

	for _, fileSystem := range s.FS {
		if test.OnlyFS != "" && test.OnlyFS != fileSystem.Name() {
			continue
		}

		for _, layer := range s.Encs {
			// (a test about one file system on one layer isn't missed on the others)
			if test.OnlyFS == "" || test.allowsLayer(layer) {
				instances = append(instances, Instance{Test: test, Enc: layer, FS: fileSystem})
			}
		}
	}

	return instances
}

// wants reports whether the selection's patterns let an instance run.
func (s Selection) wants(inst Instance) bool {
	if matchesPattern(inst, s.Skip) {
		return false
	}

	if len(s.Only) == 0 {
		return !inst.Test.Bench
	}

	return matchesPattern(inst, s.Only)
}

func matchesPattern(inst Instance, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool {
		return strings.EqualFold(p, inst.Test.ID) || strings.EqualFold(p, inst.Test.Name) || strings.EqualFold(p, inst.Name())
	})
}

// createAllInstances combines all tests with all layers and file systems, also where that makes no sense.
func createAllInstances() []Instance {
	var instances []Instance

	for _, test := range Tests() {
		for _, layer := range enc.List() {
			instances = append(instances, Instance{Test: test, Enc: layer})

			for _, fileSystem := range fs.List() {
				instances = append(instances, Instance{Test: test, Enc: layer, FS: fileSystem})
			}
		}
	}

	return instances
}

func appendDriver(drivers []string, name string) []string {
	if name == "" || slices.Contains(drivers, name) {
		return drivers
	}

	return append(drivers, name)
}
