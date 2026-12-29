// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/luks"
)

// The tests for low resources (F17, F21, F24, F25) allow any step to fail, and log how often each
// of them did.

// failureCounts contains the number of failures caused by the simulation, by step and reason.
type failureCounts map[string]int

// add counts a failure of a step, using the last line of its output as the reason.
func (a failureCounts) add(step, text string) {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	a[step+": "+report.Head(strings.TrimSpace(lines[len(lines)-1]), 260)]++
}

func (a failureCounts) log(c *harness.Ctx) {
	reasons := slices.Collect(maps.Keys(a))

	slices.SortFunc(reasons, func(x, y string) int { return a[y] - a[x] })

	for _, r := range reasons {
		c.Logf("low resources: %d x %s", a[r], r)
	}
}

// lowresContainer is a container that gets opened and closed while allocations fail.
type lowresContainer struct {
	c        *harness.Ctx
	ct       *luks.Container
	dev      string // name as used by winluks.exe
	letter   string
	failures failureCounts
}

func newLowresContainer(c *harness.Ctx, name string, ct *luks.Container) *lowresContainer {
	c.ProtectHeader(ct)

	return &lowresContainer{c: c, ct: ct, dev: fmt.Sprintf("disk%d", c.Attach(name, ct.Path, harness.DiskOpts{})),
		letter: c.NextLetter(), failures: failureCounts{}}
}

func (l *lowresContainer) winluks(args string, o vm.WinluksOpts) error {
	o.Timeout = 5 * time.Minute

	if rc, out := l.c.Winluks(args, o); rc != 0 {
		return errors.New(out)
	}

	return nil
}

func (l *lowresContainer) open() error {
	return l.winluks(fmt.Sprintf("open %s --letter %s", l.dev, l.letter), vm.WinluksOpts{Passphrase: harness.Pass(passphrase)})
}

func (l *lowresContainer) close() error {
	return l.winluks("close "+l.letter+":", vm.WinluksOpts{})
}

// forceClose closes the container even if there are open files. It tries this up to 30 times.
func (l *lowresContainer) forceClose(round int) {
	err := wait.Tries(30, 0, func() error {
		err := l.winluks("close "+l.letter+": --force", vm.WinluksOpts{})

		if err != nil && l.c.NoneOpen() {
			return nil
		}

		if err != nil {
			l.failures.add("close", err.Error())
		}

		return err
	})

	l.c.Expect(err == nil, "round %d: container could not be closed in 30 attempts:\n%v", round, err)
}

// finish checks at the end that what's left after the failures can be mounted, and is closed
// cleanly and without errors. check does the checks for the mounted volume. As allocations still
// fail, opening and closing can take a few attempts.
func (l *lowresContainer) finish(name string, check func()) {
	c := l.c
	err := wait.Tries(20, 0, l.open)

	c.Expect(err == nil, "opening the container at the end:\n%v", err)
	check()

	err = wait.Tries(20, 0, l.close)

	c.Expect(err == nil, "closing the container at the end:\n%v", err)
	c.Detach(name)
	c.HostCheckFS(c.Decrypt(l.ct), "the file system after the failures")
}
