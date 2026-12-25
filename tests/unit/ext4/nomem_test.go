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

// Allocation failures: the model's random scripts run as "try" lines while one allocation in
// 8 to 64 fails, as the driver's do under Driver Verifier's low-resources simulation, and the
// disk is pulled at the end (a commit, then nothing more). An operation that fails may fail
// anywhere inside its transaction, and what it changed before the failure is committed with
// the rest: so it must leave nothing a crash could turn into damage. The core's read-write
// mount (journal replayed, orphans finished) must leave an image e2fsck -fn finds clean, and
// so must a clean unmount when the disk isn't pulled.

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

// noMemTest is an image, which each round copies, and the model of what is on it.
type noMemTest struct {
	walker, work, base string
	model              *model
	seed               int64
}

// createScript makes one of random operations, any of which may fail.
func (n *noMemTest) createScript(rm *model, every int, pull bool) []string {
	sc := []string{fmt.Sprintf("nomem %d %d", every, rm.random.Uint32())}
	var tries []tryOp

	for len(sc) < 300 {
		before := len(sc)

		rm.generate(&sc, &tries, "w")

		// every line may fail: the errors the model expects become try lines too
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
		// the last commit, as the driver's timer or a flush makes one, then the disk is gone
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

// logFailures says how many lines of a script failed, and when the volume turned read-only.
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
