// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"os"
	"path/filepath"
	"time"

	"volume-drivers.test/internal/common/hostexec"
)

// FetchSuite makes sure that a third-party test suite is in build/. If marker doesn't exist it runs
// the script in tests/thirdparty/ that downloads the suite.
func (c *Ctx) FetchSuite(script, marker string) string {
	path := filepath.Join(c.Root, "build", marker)

	if _, err := os.Stat(path); err == nil {
		return path
	}

	r, err := hostexec.Run(nil, 2*time.Hour, filepath.Join(c.Root, "tests", "thirdparty", script))

	c.Must(err, "%s", script)
	c.Expect(r.Code == 0, "%s failed:\n%s", script, r.Output())

	return path
}
