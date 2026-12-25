// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"

	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
)

// Instance is one concrete test execution for a specific (Test, Enc, FS) tuple.
type Instance struct {
	Test *Test
	Enc  enc.Layer     // never nil
	FS   fs.FileSystem // nil for RawBlock tests
}

// Name formats the instance identifier: e.g. "L3", "F1[ext4@none]", "F2[ntfs@luks]".
func (i Instance) Name() string {
	if i.FS == nil {
		if i.Test.OnlyEnc != "" {
			return i.Test.ID
		}

		return fmt.Sprintf("%s[none@%s]", i.Test.ID, i.Enc.Name())
	}

	return fmt.Sprintf("%s[%s@%s]", i.Test.ID, i.FS.Name(), i.Enc.Name())
}

// LayerLabel returns a short display label for listings ("block" or "fs").
func (i Instance) LayerLabel() string {
	if i.FS == nil {
		return "block"
	}

	return "fs"
}

// findSkipReason says why the test can't run in this combination ("": it can).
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

// isOwnDriver reports whether a file system's driver is one of ours (one the harness deploys).
func isOwnDriver(f fs.FileSystem) bool {
	_, ok := f.(fs.Driver)

	return ok
}
