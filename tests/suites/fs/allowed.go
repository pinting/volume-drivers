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

// The low-resources tests (F17, F21, F24, F25) allow any step to fail, and log how often each did.

// allowed counts the failures the simulation caused, by what failed and why.
type allowed map[string]int

// add counts a failure of a step, by the last line of what it said.
func (a allowed) add(step, text string) {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	a[step+": "+report.Head(strings.TrimSpace(lines[len(lines)-1]), 260)]++
}

func (a allowed) log(c *harness.Ctx) {
	reasons := slices.Collect(maps.Keys(a))
	slices.SortFunc(reasons, func(x, y string) int { return a[y] - a[x] })
	for _, r := range reasons {
		c.Logf("low resources: %d x %s", a[r], r)
	}
}

// lowresContainer is a container that is opened and closed while allocations fail.
type lowresContainer struct {
	c        *harness.Ctx
	ct       *luks.Container
	dev      string // in winluks.exe's syntax
	letter   string
	failures allowed
}

func newLowresContainer(c *harness.Ctx, name string, ct *luks.Container) *lowresContainer {
	c.ProtectHeader(ct)
	return &lowresContainer{c: c, ct: ct, dev: fmt.Sprintf("disk%d", c.Attach(name, ct.Path, harness.DiskOpts{})),
		letter: c.Letter(), failures: allowed{}}
}

func (l *lowresContainer) winluks(args string, o vm.WinluksOpts) error {
	o.Timeout = 5 * time.Minute
	if rc, out := l.c.Winluks(args, o); rc != 0 {
		return errors.New(out)
	}
	return nil
}

func (l *lowresContainer) open() error {
	return l.winluks(fmt.Sprintf("open %s --letter %s", l.dev, l.letter), vm.WinluksOpts{Passphrase: harness.Pass(pw)})
}

func (l *lowresContainer) close() error { return l.winluks("close "+l.letter+":", vm.WinluksOpts{}) }

// forceClose closes the container even with files open, in 30 attempts at most.
func (l *lowresContainer) forceClose(round int) {
	err := wait.Tries(30, 0, func() error {
		err := l.winluks("close "+l.letter+": --force", vm.WinluksOpts{})
		if err != nil && l.noneOpen() {
			return nil
		}
		if err != nil {
			l.failures.add("close", err.Error())
		}
		return err
	})
	l.c.Expect(err == nil, "round %d: container could not be closed in 30 attempts:\n%v", round, err)
}

func (l *lowresContainer) noneOpen() bool {
	return strings.Contains(l.c.Status(), "no containers are open")
}

// finish checks at the end that what the failures left is mounted (check looks at the volume),
// closed clean and whole. Allocations still fail, so opening and closing may take a few tries.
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
