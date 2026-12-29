// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	harness.Register(harness.Test{
		ID:           "F17",
		Name:         "lowres",
		Run:          testLowres,
		OnlyEnc:      "luks",
		OnlyEncWhy:   "tests WinLUKS under Driver Verifier low-resources simulation",
		LowResources: true,
		Title:        "low-resources simulation (Driver Verifier fails allocations at random): open/write/verify/forced-close loops; failures allowed, crashes/leaks/corruption forbidden",
	})
}

var (
	lowresFailRE = regexp.MustCompile(`(?m)^(XFAIL|WFAIL|WRITEFAIL): (.*)$`)
	lowresGoneRE = regexp.MustCompile(`WFAIL: .*(Could not find|cannot find)`)
	// the last attempt to write found that the volume had become read-only, after an earlier one had
	// failed because of a lack of memory
	lowresReadOnlyRE = regexp.MustCompile(`(?s)WRITEFAIL: [^\n]*write protected.*\(first: [^\n]*Insufficient system resources`)
)

//go:embed lowres_round.ps1
var lowresRoundScript string

var lowresHashRE = regexp.MustCompile(`(?m)^(X|W|WRITTEN)=([0-9a-f]{64})`)

// lowresRounds are several rounds using the same container, each of which reads what the previous
// one has written.
type lowresRounds struct {
	*lowresContainer
	hashX   string // hash of x.bin, which exists from the start, or "" if the host's tools can't write files
	flushed string // hash of w.bin from the last round that managed to flush it

	opened   int
	forced   int // number of times it was closed with an open file
	verified int
}

func testLowres(c *harness.Ctx) {
	const rounds = 60

	c.WaitFaults()

	files := filterHostFiles(c, image.Files{"x.bin": pattern.Bytes(1, 1, 1<<20)})
	container := c.CreateFSContainer("lowres", luks.Default(), 128*MiB, c.FS, files)
	r := &lowresRounds{
		lowresContainer: newLowresContainer(c, "lowres", container),
		hashX:           files.Hash()["x.bin"],
	}

	for round := range rounds {
		r.run(round)
	}

	r.failures.log(c)
	c.Logf("low resources: %d/%d opens (%d forced with open file), %d verified writes, deliberate allocation failures: %d",
		r.opened, rounds, r.forced, r.verified, c.ExpectFaults())

	c.Expect(r.opened >= 3 && r.verified >= 1, "too few opens (%d) or verified writes (%d)", r.opened, r.verified)
	r.finish("lowres", r.checkEnd)
}

func (r *lowresRounds) run(round int) {
	if err := r.open(); err != nil {
		r.failures.add("open", err.Error())
		r.c.Expect(!strings.Contains(err.Error(), "in use") || !r.c.NoneOpen(),
			"round %d: disk held open despite no active container (leaked handle):\n%v", round, err)

		return
	}

	r.opened++

	hashes, out := r.useFiles(round)

	r.check(fmt.Sprintf("round %d", round), hashes, out)

	for _, found := range lowresFailRE.FindAllStringSubmatch(out, -1) {
		r.failures.add(found[1], found[2])
	}

	r.flushed = hashes["WRITTEN"]

	if round%4 != 3 {
		r.forceClose(round)

		return
	}

	holder := r.holdFile()

	r.forceClose(round)

	if holder != 0 {
		r.c.Guest.Kill(holder)

		r.forced++
	}
}

// useFiles reads and writes files. It returns their hashes by name, leaving out any that failed,
// and the output.
func (r *lowresRounds) useFiles(seed int) (map[string]string, string) {
	script := harness.RenderPS(lowresRoundScript, map[string]string{"l": r.letter, "i": strconv.Itoa(seed)})
	out := r.c.RunPS(script, 5*time.Minute).Stdout
	hashes := map[string]string{}

	for _, found := range lowresHashRE.FindAllStringSubmatch(out, -1) {
		hashes[found[1]] = found[2]
	}

	return hashes, out
}

// check compares what a round has read with what should be there.
func (r *lowresRounds) check(when string, hashes map[string]string, out string) {
	r.c.Expect(hashes["X"] == "" || hashes["X"] == r.hashX, "x.bin corrupted under low resources (%s)\n%s", when, out)

	if r.flushed == "" {
		return
	}

	r.c.Expect(hashes["W"] == "" || hashes["W"] == r.flushed, "flushed w.bin read back wrong (%s)\n%s", when, out)
	r.c.Expect(!lowresGoneRE.MatchString(out), "flushed w.bin disappeared after reopen (%s)\n%s", when, out)

	if hashes["W"] != "" {
		r.verified++
	}
}

// holdFile opens a file, so that the next close has to deal with this. It returns the PID, or 0 if
// all attempts have failed because of the simulation, which is allowed.
func (r *lowresRounds) holdFile() int {
	holder := 0
	_ = wait.Tries(3, 0, func() error {
		pid, err := r.c.Guest.Hold(vm.OpenShared(r.letter + `:\held.txt`))

		if err != nil {
			r.failures.add("hold", err.Error())

			return err
		}

		holder = pid

		return nil
	})

	return holder
}

func (r *lowresRounds) checkEnd() {
	hashes, out := r.useFiles(1000)

	r.check("at the end", hashes, out)

	written := hashes["WRITTEN"] != ""

	// WinBtrfs becomes read-only if a commit fails, like Btrfs on Linux, and stays like this until
	// it's mounted again. This is intentional. Here it happens because of a lack of memory, as a
	// commit allocates a lot of it. Allow this if it's what the log shows.
	if !written && r.c.FS.Name() == "btrfs" && lowresReadOnlyRE.MatchString(out) {
		r.c.Logf("at the end: WinBtrfs went read-only after a commit failed for want of memory (by design)")

		written = true
	}

	read := (r.hashX == "" || hashes["X"] != "") && (r.flushed == "" || hashes["W"] != "")

	r.c.Expect(read && written, "at the end:\n%s", out)
}
