// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
)

// Passphrase is the default passphrase for test containers.
const Passphrase = enc.DefaultPassphrase

// Ctx is a single test instance's execution context. Helpers fail fast (like testing.T.Fatal)
// so tests read linearly as steps and assertions.
type Ctx struct {
	*Env
	Test  *Test
	Enc   enc.Layer     // active encryption/block layer ("none", "luks", ...)
	FS    fs.FileSystem // active file system (nil for RawBlock tests)
	Guest *vm.Guest     // administrator guest session
	Seed  uint64        // per-test deterministic seed
	Work  string        // this instance's scratch directory (<run work>/t/<instance>), removed when it passes

	// ExpectDriverCorruption tells file system driver cleanup that corrupt-image errors
	// in the kernel log are expected for this test (e.g. E11).
	ExpectDriverCorruption bool

	protected  []protectedRegion
	caches     []*nbdcache.Server
	letters    []string
	cleanupFns []func()
}

// Fatalf fails the current test immediately with a formatted message.
func (c *Ctx) Fatalf(format string, args ...any) {
	panic(failure{message: fmt.Sprintf(format, args...)})
}

// Expect fails the test unless cond is true.
func (c *Ctx) Expect(cond bool, format string, args ...any) {
	if !cond {
		c.Fatalf(format, args...)
	}
}

// Must aborts the test with ERROR if err is non-nil (harness/setup error).
func (c *Ctx) Must(err error, what string, args ...any) {
	if err != nil {
		panic(failure{message: fmt.Sprintf(what, args...) + ": " + err.Error(), isErr: true})
	}
}

// Logf writes a timestamped message to the run log.
func (c *Ctx) Logf(format string, args ...any) {
	report.Logf(format, args...)
}

// GetEnvInt returns an environment variable's number, or def (for the length of long tests).
func GetEnvInt(name string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return n
	}

	return def
}

// Path returns a path inside the run's scratch directory.
func (c *Ctx) Path(name string) string {
	return filepath.Join(c.Work, name)
}

// SharedPath returns a path in the run's shared scratch directory, for artifacts cached
// across test instances (Cache); it outlives the per-test directories.
func (e *Env) SharedPath(name string) string {
	return filepath.Join(e.Work, "shared", name)
}

// SharedRAMPath is SharedPath on a tmpfs, for the little that needs one (files with large xattrs).
func (e *Env) SharedRAMPath(name string) string {
	return filepath.Join(filepath.Dir(e.VM.Dir), "shared", name)
}

// NextLetter allocates the next unused test drive letter (P, Q, R, ...).
func (c *Ctx) NextLetter() string {
	l := string(rune('P' + len(c.letters)))
	c.letters = append(c.letters, l)

	return l
}

// Defer registers a cleanup callback run in LIFO order when the test ends.
func (c *Ctx) Defer(fn func()) {
	c.cleanupFns = append(c.cleanupFns, fn)
}

// Cache computes a value once per run and reuses it across test instances.
func (c *Ctx) Cache(key string, compute func() any) any {
	if v, ok := c.cache[key]; ok {
		return v
	}

	v := compute()
	c.cache[key] = v

	return v
}
