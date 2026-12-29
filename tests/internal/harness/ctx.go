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

// Ctx is the context of a single test instance. If a helper fails it ends the test immediately,
// like testing.T.Fatal, so that a test can be read as a sequence of steps and assertions.
type Ctx struct {
	*Env
	Test  *Test
	Enc   enc.Layer     // encryption layer ("none", "luks", ...)
	FS    fs.FileSystem // filesystem (nil for RawBlock tests)
	Guest *vm.Guest     // session as an administrator
	Seed  uint64        // seed for this test
	Work  string        // directory for this instance (<run work>/t/<instance>), deleted if it passes

	// ExpectDriverCorruption means that messages in the driver's log about a corrupted image are
	// expected for this test, e.g. E11.
	ExpectDriverCorruption bool

	protected  []protectedRegion
	caches     []*nbdcache.Server
	letters    []string
	cleanupFns []func()
}

// Fatalf fails the test immediately with a formatted message.
func (c *Ctx) Fatalf(format string, args ...any) {
	panic(failure{message: fmt.Sprintf(format, args...)})
}

// Expect fails the test unless cond is true.
func (c *Ctx) Expect(cond bool, format string, args ...any) {
	if !cond {
		c.Fatalf(format, args...)
	}
}

// Must ends the test with ERROR if err isn't nil, for problems with the harness or setup.
func (c *Ctx) Must(err error, what string, args ...any) {
	if err != nil {
		panic(failure{message: fmt.Sprintf(what, args...) + ": " + err.Error(), isErr: true})
	}
}

// Logf writes a timestamped message to the run log.
func (c *Ctx) Logf(format string, args ...any) {
	report.Logf(format, args...)
}

// GetEnvInt returns the value of an environment variable as a number, or def. This is used for the
// duration of long tests.
func GetEnvInt(name string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return n
	}

	return def
}

// Path returns a path in this instance's directory.
func (c *Ctx) Path(name string) string {
	return filepath.Join(c.Work, name)
}

// SharedPath returns a path in the directory shared by all tests of a run, for anything used with
// Cache. It doesn't get deleted along with the directories of the tests.
func (e *Env) SharedPath(name string) string {
	return filepath.Join(e.Work, "shared", name)
}

// SharedRAMPath is like SharedPath but on a tmpfs, for the few files that need this (those with
// large xattrs).
func (e *Env) SharedRAMPath(name string) string {
	return filepath.Join(filepath.Dir(e.VM.Dir), "shared", name)
}

// NextLetter returns the next unused drive letter (P, Q, R, ...).
func (c *Ctx) NextLetter() string {
	l := string(rune('P' + len(c.letters)))
	c.letters = append(c.letters, l)

	return l
}

// Defer registers a function to be called at the end of the test. The last one registered gets
// called first.
func (c *Ctx) Defer(fn func()) {
	c.cleanupFns = append(c.cleanupFns, fn)
}

// Cache returns the result of compute, which is only called once per run and shared by all test
// instances.
func (c *Ctx) Cache(key string, compute func() any) any {
	if v, ok := c.cache[key]; ok {
		return v
	}

	v := compute()
	c.cache[key] = v

	return v
}
