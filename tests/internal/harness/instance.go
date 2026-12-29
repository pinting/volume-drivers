// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"

	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
)

// Instance is a test with a specific encryption layer and filesystem.
type Instance struct {
	Test *Test
	Enc  enc.Layer     // never nil
	FS   fs.FileSystem // nil for RawBlock tests
}

// Name returns the name of the instance, e.g. "L3", "F1[ext4@none]" or "F2[ntfs@luks]".
func (i Instance) Name() string {
	if i.FS == nil {
		if i.Test.OnlyEnc != "" {
			return i.Test.ID
		}

		return fmt.Sprintf("%s[none@%s]", i.Test.ID, i.Enc.Name())
	}

	return fmt.Sprintf("%s[%s@%s]", i.Test.ID, i.FS.Name(), i.Enc.Name())
}

// LayerLabel returns a short label for lists ("block" or "fs").
func (i Instance) LayerLabel() string {
	if i.FS == nil {
		return "block"
	}

	return "fs"
}

// findSkipReason returns why the test can't be run in this combination, or "" if it can.
func (i Instance) findSkipReason() string {
	test := i.Test

	if i.FS != nil && test.SkipOn != nil {
		if why := test.SkipOn(i.FS.Name(), i.Enc.IsEncrypted()); why != "" {
			return why
		}
	}

	switch {
	case !test.allowsLayer(i.Enc) && test.OnlyEncWhy != "":
		return test.OnlyEncWhy
	case !test.allowsLayer(i.Enc):
		return "requires encryption layer " + test.OnlyEnc
	case i.FS != nil && test.Needs != nil && !test.Needs(i.FS.Caps()):
		return i.FS.Windows() + " has no " + test.NeedsWhat
	case test.OwnDriver && !isOwnDriver(i.FS):
		return "Windows' own driver: the simulation fails only ours"
	default:
		return ""
	}
}

// isOwnDriver returns whether the driver for a filesystem is one of ours, i.e. installed by the
// harness.
func isOwnDriver(f fs.FileSystem) bool {
	_, ok := f.(fs.Driver)

	return ok
}
