// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestNoMem makes memory allocations fail. It runs the model's random scripts as try lines, with
// one in 8 to 64 allocations failing, like for the driver when Driver Verifier simulates low
// resources. At the end the disk is unplugged, i.e. there's a commit and nothing after that. An
// operation can fail anywhere within its transaction, and what it has changed up to then still gets
// committed. So it mustn't leave behind anything that a crash could turn into corruption. After the
// core has mounted the image read-write, replaying the journal and removing orphans, e2fsck -fn
// must find no errors. The same goes for a normal unmount if the disk isn't unplugged.

func TestNoMem(t *testing.T) {
	requireMemory(t)

	pt := newProfileTests(t)
	names := []string{"default", "1k", "ext3", "bigalloc", "inline_data", "htree-4k", "ea_inode", "quota"}

	for i, p := range findProfiles(t, names) {
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()

			n := &noMemTest{walker: pt.walker, work: createWorkDir(t, "nomem-"+p.Name), seed: getSeed(7000 + i)}
			n.base = filepath.Join(n.work, "base.img")
			n.model = newModel(p, n.base, pt.createImage(t, p, n.base), n.seed)
			n.model.root.children["w"] = newFolder(0755)

			runEntries(t, n.walker, n.base, "mkdir w 755")

			for round := range getEnvInt("NOMEM_TEST_ROUNDS", 16) {
				n.checkRound(t, round)
			}
		})
	}
}

// noMemTest contains an image, which is copied for each round, and the model of what's on it.
type noMemTest struct {
	walker, work, base string
	model              *model
	seed               int64
}

// createScript returns a script of random operations, all of which are allowed to fail.
func (n *noMemTest) createScript(rm *model, every int, pull bool) []string {
	sc := []string{fmt.Sprintf("nomem %d %d", every, rm.random.Uint32())}
	var tries []tryOp

	for len(sc) < 300 {
		before := len(sc)

		rm.generate(&sc, &tries, "w")

		// Any line can fail, so also change those with errors that the model expects to try lines.
		kept := sc[:before]

		for _, l := range sc[before:] {
			if strings.HasPrefix(l, "expect ") {
				continue
			}

			if !strings.HasPrefix(l, "try ") {
				l = "try " + l
			}

			kept = append(kept, l)
		}

		sc = kept
	}

	if pull {
		// Do a last commit, as the driver does because of its timer or a flush, after which the disk is
		// gone.
		return append(sc, "try commit", "crash")
	}

	for _, path := range slices.Sorted(maps.Keys(rm.held)) {
		sc = append(sc, "try release "+path)
	}

	return sc
}

func (n *noMemTest) checkRound(t *testing.T, round int) {
	random := rand.New(rand.NewSource(n.seed*1000 + int64(round)))
	every := []int{8, 16, 32, 64}[random.Intn(4)]
	pull := random.Intn(4) != 0
	name := filepath.Join(n.work, fmt.Sprintf("nomem%d", round))
	script := writeScript(t, name+".txt", n.createScript(n.model.clone(random), every, pull)...)
	img := name + ".img"

	copyFile(t, n.base, img)

	what := fmt.Sprintf("round %d (one allocation in %d fails, pulled %v; %s)", round, every, pull, script)
	stdout, stderr, code := runWalker(n.walker, []string{"E4_TRACE_LINES=1"}, "-q", "-w", img, "run", script)

	if code != 0 && !(code == 1 && !pull && strings.Contains(stderr, "unmount:")) {
		t.Fatalf("%s: exit %d\n%s", what, code, getTail(stderr))
	}

	logFailures(t, what, stdout)

	nothing := writeScript(t, filepath.Join(n.work, "nothing.txt"))
	_, stderr, code = runWalker(n.walker, nil, "-w", img, "run", nothing)

	if code != 0 {
		t.Fatalf("%s: the read-write mount afterwards: exit %d\n%s", what, code, getTail(stderr))
	}

	checkImage(t, img, what+", mounted read-write again by the core")

	if !keepsWork() {
		os.Remove(img)
		os.Remove(script)
	}
}

// logFailures logs how many lines of a script have failed, and when the volume became read-only.
func logFailures(t *testing.T, what, out string) {
	t.Helper()

	tried := strings.Count(out, "try ")
	failed := tried - strings.Count(out, " OK\n")
	readOnly := "never"
	before, _, found := strings.Cut(out, " ROFS\n")

	if found {
		readOnly = fmt.Sprintf("after %d lines", strings.Count(before, "try ")-1)
	}

	t.Logf("%s: %d of %d lines failed; read-only %s", what, failed, tried, readOnly)
}
