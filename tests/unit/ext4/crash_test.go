// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

// These tests simulate power cuts. A random script is run on an image with a journal until a random
// write. At that point the host's device (os_host.c) cuts the power, keeping a random subset of the
// writes that are still in its simulated volatile cache. After this we check that:
// - The core sees the same tree with a read-only mount (replaying the journal in memory) and a
//   read-write mount (replaying the journal and removing orphans), and e2fsck -fn finds no errors
//   after the read-write mount.
// - The tree is also the same after e2fsck has replayed the journal in a copy, i.e. Linux can read
//   our journal.
// - The metadata (names, types, modes, owners, links, sizes, symlinks, devices) is that of the
//   model after one of the operations between the last explicit commit and the one interrupted by
//   the power cut. This means that transactions are atomic, and that nothing gets lost after it's
//   been committed.

var writesRE = regexp.MustCompile(`(?m)^writes (\d+)$`)

func TestCrash(t *testing.T) {
	requireMemory(t)

	pt := newProfileTests(t)
	names := []string{"default", "1k", "ext3", "bigalloc", "inline_data", "meta_bg", "htree-4k", "casefold", "ea_inode",
		"32bit-nocsum", "inode128", "quota", "quota-ea"}

	for i, p := range findProfiles(t, names) {
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()

			c := &crashTest{walker: pt.walker, work: createWorkDir(t, "crash-"+p.Name), seed: getSeed(5000 + i)}
			c.base = filepath.Join(c.work, "base.img")
			c.original = pt.createImage(t, p, c.base)
			c.model = newModel(p, c.base, c.original, c.seed)

			c.runFillBatch(t)

			for round := range getEnvInt("CRASH_TEST_ROUNDS", 12) {
				c.checkRound(t, round)
			}
		})
	}
}

// crashTest contains an image, which is copied for each round, and the model of what's on it.
type crashTest struct {
	walker, work, base string
	original           ext4img.Tree // contents before adding the model's files
	model              *model
	seed               int64
}

// runFillBatch runs the first batch without a power cut, in order to fill the tree. The results of
// its try lines are applied to the model.
func (c *crashTest) runFillBatch(t *testing.T) {
	c.model.root.children["w"] = newFolder(0755)
	sc := []string{"mkdir w 755"}
	var tries []tryOp

	for len(sc) < 200 {
		c.model.generate(&sc, &tries, "w")
	}

	c.model.releaseAll(&sc)
	settleTries(t, sc, tries, runEntries(t, c.walker, c.base, sc...))
	checkImage(t, c.base, "the fill batch")
}

// crashScript is a random script along with what the metadata can be after each of its entries.
// snaps[0] is for before the first one.
type crashScript struct {
	entries []string
	snaps   []map[string]string
	// Some operations consist of several entries and are half done after one of them. In this case the
	// state is that of the entry before or after, except for the names in this text.
	loose map[int]string
}

func newCrashScript(m *model) *crashScript {
	s := &crashScript{snaps: []map[string]string{m.describeAll()}, loose: map[int]string{}}
	var tries []tryOp
	same := func() { s.snaps = append(s.snaps, s.snaps[len(s.snaps)-1]) }

	for len(s.entries) < 150 {
		before := len(s.entries)

		m.generate(&s.entries, &tries, "w")

		for j := before + 1; j < len(s.entries); j++ {
			same()

			s.loose[len(s.snaps)-1] = strings.Join(s.entries[before:], "\n")
		}

		if len(s.entries) > before {
			s.snaps = append(s.snaps, m.describeAll())
		}

		if m.random.Intn(25) == 0 {
			s.entries = append(s.entries, "commit")

			same()
		}
	}

	m.releaseAll(&s.entries)

	for len(s.snaps) <= len(s.entries) {
		same()
	}

	return s
}

// findBounds returns the entries between which the state of the metadata has to be, if the last
// line completed by the core was lastLine. These are the last explicit commit, the last entry
// completed, and the one interrupted by the power cut.
func (s *crashScript) findBounds(lastLine int) (int, int, int) {
	lineOf := countLines(s.entries)
	committed, done := 0, 0

	for i, entry := range s.entries {
		if lineOf[i+1] > lastLine {
			break
		}

		done = i + 1

		if entry == "commit" {
			committed = done
		}
	}

	return committed, done, min(done+1, len(s.entries))
}

// compareClosest compares got with the metadata after each of the entries from first to last. It
// returns nil if there's a match, or otherwise the differences from the closest one.
func (s *crashScript) compareClosest(got map[string]string, first, last int) []string {
	var closest []string

	for k := last; k >= first; k-- {
		differences := s.compareWith(got, k)

		if len(differences) == 0 {
			return nil
		}

		if closest == nil || len(differences) < len(closest) {
			closest = differences
		}
	}

	return closest
}

// compareWith compares got with the metadata after an entry.
func (s *crashScript) compareWith(got map[string]string, entry int) []string {
	differences := compareMeta(s.snaps[entry], got)
	text, isLoose := s.loose[entry]

	if !isLoose || len(differences) == 0 {
		return differences
	}

	return slices.DeleteFunc(compareMeta(s.snaps[entry+1], got), func(difference string) bool {
		path := strings.TrimPrefix(strings.TrimPrefix(difference, "missing "), "unexpected ")
		path, _, _ = strings.Cut(path, ": got ")

		return strings.Contains(text, path)
	})
}

// countWrites runs a script on a copy of the image without a power cut, and returns the number of
// writes.
func (c *crashTest) countWrites(t *testing.T, round int, script, img string) int {
	t.Helper()
	copyFile(t, c.base, img)

	_, stderr, code := runWalker(c.walker, []string{"E4_REPORT_WRITES=1"}, "-w", img, "run", script)
	found := writesRE.FindStringSubmatch(stderr)

	if code != 0 || found == nil {
		t.Fatalf("round %d: the uncut run: exit %d\n%s", round, code, getTail(stderr))
	}

	writes, _ := strconv.Atoi(found[1])

	return writes
}

// cutPower runs a script on a copy of the image with a power cut at a random write. It returns the
// last line that was completed, and where the power was cut.
func (c *crashTest) cutPower(t *testing.T, round int, script, img string) (int, string) {
	t.Helper()

	total := c.countWrites(t, round, script, img)
	// The power is cut instead of the write after this one, so there has to be another write. The
	// number of writes varies slightly between runs, because some commits are caused by a timer.
	cut := 1 + rand.New(rand.NewSource(c.seed+int64(round))).Intn(max(1, total-5))

	copyFile(t, c.base, img)

	stdout, stderr, code := runWalker(c.walker, []string{
		"E4_TRACE_LINES=1",
		fmt.Sprintf("E4_CRASH_AFTER_WRITES=%d", cut),
		fmt.Sprintf("E4_CRASH_SEED=%d", round+1),
	}, "-w", img, "run", script)

	if code != 99 {
		t.Fatalf("round %d: cut at write %d of %d: exit %d, want the cut (99)\n%s",
			round, cut, total, code, getTail(stderr))
	}

	lastLine := 0

	for line := range strings.Lines(stdout) {
		if number, ok := strings.CutPrefix(strings.TrimSpace(line), "@ "); ok {
			lastLine, _ = strconv.Atoi(number)
		}
	}

	return lastLine, fmt.Sprintf("write %d of %d", cut, total)
}

// checkReplays has both the core and e2fsck replay the journal in an image. It returns the
// resulting tree, which has to be the same for both.
func (c *crashTest) checkReplays(t *testing.T, img, what string) ext4img.Tree {
	t.Helper()

	linux := img + "-linux"

	copyFile(t, img, linux)

	readOnly := walkImage(t, c.walker, 0, img)
	nothing := writeScript(t, filepath.Join(c.work, "nothing.txt"))
	_, stderr, code := runWalker(c.walker, nil, "-w", img, "run", nothing)

	if code != 0 {
		t.Fatalf("%s: the read-write mount after the cut: exit %d\n%s", what, code, getTail(stderr))
	}

	checkImage(t, img, what+", replayed by the core")

	written := walkImage(t, c.walker, 0, img)

	compareTrees(t, what+": read-only vs read-write mount", readOnly, written, false)

	if isTornForGood(linux) {
		t.Logf("%s: the superblock is torn, and there's no backup", what)
		copyFile(t, img, linux)
	}

	if leavesValues(repairImage(t, linux, what)) {
		t.Logf("%s: e2fsck has left a deleted file's xattr behind", what)
	} else {
		checkImage(t, linux, what+", replayed by e2fsck")
		compareTrees(t, what+": the core's replay vs e2fsck's", written, walkImage(t, c.walker, 0, linux), true)
	}

	if !keepsWork() {
		os.Remove(linux)
	}

	return written
}

// isTornForGood returns whether only the core can recover this volume, because the power cut has
// left it with a half-written superblock, and it only has one group and so no backup.
func isTornForGood(img string) bool {
	info, _ := exec.Command("dumpe2fs", img).CombinedOutput()

	return strings.Contains(string(info), "Superblock checksum does not match") &&
		!strings.Contains(string(info), "Backup superblock")
}

// leavesValues returns whether we've hit a bug in e2fsck, which is in version 1.47.2 and also
// happens with images that were only ever used by e2fsprogs. When it deletes an orphan it doesn't
// delete the inodes containing the values of its xattrs. It then finds these a moment later, moves
// them to lost+found and gets the quota wrong.
func leavesValues(repairs string) bool {
	return strings.Contains(repairs, "Clearing orphaned inode") && strings.Contains(repairs, "has EA_INODE flag set")
}

// repairImage runs e2fsck, which is allowed to find errors as long as it can correct all of them
// (exit code 1). It returns the output.
func repairImage(t *testing.T, img, what string) string {
	t.Helper()

	cmd := exec.Command("e2fsck", "-fy", img)
	out, err := cmd.CombinedOutput()

	if err != nil && (cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1) {
		t.Fatalf("%s: e2fsck -fy: %v\n%s", what, err, getTail(string(out)))
	}

	return string(out)
}

func (c *crashTest) checkRound(t *testing.T, round int) {
	random := rand.New(rand.NewSource(c.seed*1000 + int64(round)))
	script := newCrashScript(c.model.clone(random))
	file := writeScript(t, filepath.Join(c.work, fmt.Sprintf("round%d.txt", round)), script.entries...)
	img := filepath.Join(c.work, fmt.Sprintf("round%d.img", round))
	lastLine, where := c.cutPower(t, round, file, img)
	committed, done, last := script.findBounds(lastLine)
	what := fmt.Sprintf("round %d (cut at %s, after entry %d of %d; %s)", round, where, done, len(script.entries), file)

	tree := c.checkReplays(t, img, what)
	differences := script.compareClosest(c.describeModelled(tree), committed, last)

	if differences != nil {
		t.Errorf("%s: the metadata is no model state after entries %d..%d; closest:\n  %s",
			what, committed, last, strings.Join(differences[:min(15, len(differences))], "\n  "))
	}

	for path, entry := range c.original {
		if tree[path] == nil || !isSameFile(entry, tree[path]) {
			t.Errorf("%s: original %s changed", what, path)
		}
	}

	if t.Failed() {
		t.FailNow()
	}

	if !keepsWork() {
		os.Remove(img)
	}
}

// describeModelled returns the metadata of everything known to the model, i.e. all except for the
// original files.
func (c *crashTest) describeModelled(tree ext4img.Tree) map[string]string {
	metadata := map[string]string{}

	for path, entry := range tree {
		if c.original[path] == nil {
			metadata[path] = describeMeta(entry)
		}
	}

	return metadata
}

func isSameFile(a, b *ext4img.Entry) bool {
	return a.Typ == b.Typ && (a.Typ == 'd' || a.Content == b.Content && a.Size == b.Size)
}
