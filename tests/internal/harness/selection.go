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

// Selection specifies which tests to run, and with which encryption layers and filesystems.
type Selection struct {
	Encs       []enc.Layer     // encryption layers, e.g. none and luks
	FS         []fs.FileSystem // filesystems for FS tests (ntfs, exfat, ext4, btrfs)
	IncludeRaw bool            // include RawBlock tests (fs = none)
	Only       []string        // only include these IDs, names or instance names (empty for all)
	Skip       []string        // exclude these IDs, names or instance names
}

// Skipped is an instance that doesn't get run, and the reason for this.
type Skipped struct {
	Instance Instance
	Why      string
}

// VerifierDrivers returns the names of the kernel drivers for the selected encryption layers and
// filesystems, for use with Driver Verifier.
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

// Check returns an error if a pattern in Only or Skip doesn't match any test. Otherwise a typo
// would run nothing, or something that was supposed to be left out.
func (s Selection) Check() error {
	instances := createAllInstances()

	for _, pattern := range slices.Concat(s.Only, s.Skip) {
		if !slices.ContainsFunc(instances, func(i Instance) bool { return matchesPattern(i, []string{pattern}) }) {
			return fmt.Errorf("no test is called %q (wltest list --enc all --fs none,all)", pattern)
		}
	}

	return nil
}

// Expand returns the instances to run, and those that are left out for a reason worth mentioning.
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

// createInstances combines a test with those of the selected layers and filesystems that it applies
// to.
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
			// nobody expects a test for a specific filesystem and layer to be run on the others
			if test.OnlyFS == "" || test.allowsLayer(layer) {
				instances = append(instances, Instance{Test: test, Enc: layer, FS: fileSystem})
			}
		}
	}

	return instances
}

// wants returns whether an instance matches the patterns of the selection.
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

// createAllInstances combines all tests with all layers and filesystems, including combinations
// that make no sense.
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
