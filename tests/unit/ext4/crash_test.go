// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

// Power cuts: a random script runs on a journalled image until a random write, where the
// host device (os_host.c) cuts the power and keeps a random subset of the writes still in
// its simulated volatile cache. Then:
//   - the core's read-only mount (journal replayed in memory) and its read-write mount
//     (journal replayed, orphans finished) must show the same tree, and e2fsck -fn must
//     find nothing after the read-write mount;
//   - e2fsck's own replay of a copy must give the same tree: Linux reads our journal;
//   - the metadata (names, types, modes, owners, links, sizes, symlinks, devices) must
//     be the model's after some operation between the last explicit commit and the one
//     the cut interrupted: transactions are atomic and nothing committed is lost.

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

var writesRe = regexp.MustCompile(`(?m)^writes (\d+)$`)

func TestCrash(t *testing.T) {
	needsMemory(t)

	pt := newProfileTests(t)
	names := []string{"default", "1k", "ext3", "bigalloc", "inline_data", "meta_bg", "htree-4k", "casefold", "ea_inode",
		"32bit-nocsum", "inode128", "quota", "quota-ea"}

	for i, p := range profilesNamed(t, names) {
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()

			c := &crashTest{walker: pt.walker, work: workDir(t, "crash-"+p.Name), seed: seedFrom(5000 + i)}
			c.base = filepath.Join(c.work, "base.img")
			c.orig = pt.image(t, p, c.base)
			c.model = initModelForImage(p, c.base, c.orig, c.seed)

			c.fill(t)

			for round := range envInt("CRASH_TEST_ROUNDS", 12) {
				c.round(t, round)
			}
		})
	}
}

// crashTest is an image, which each round copies, and the model of what is on it.
type crashTest struct {
	walker, work, base string
	orig               ext4img.Tree // what was there before the model's files
	model              *model
	seed               int64
}

// fill runs a first batch without a cut, which fills the tree; its tries settle the model.
func (c *crashTest) fill(t *testing.T) {
	c.model.root.children["w"] = newDir(0755)
	sc := []string{"mkdir w 755"}
	var tries []tryOp

	for len(sc) < 200 {
		c.model.gen(&sc, &tries, "w")
	}

	c.model.releaseAll(&sc)
	settle(t, sc, tries, runEntries(t, c.walker, c.base, sc...))
	fsck(t, c.base, "the fill batch")
}

// crashScript is a random script, and what the metadata may be after each of its entries (snaps[0]: before the first).
type crashScript struct {
	entries []string
	snaps   []map[string]string
	// after some entries an operation of several is half done: the state is that of the entry before or after, but
	// for the names in this text
	loose map[int]string
}

func newCrashScript(m *model) *crashScript {
	s := &crashScript{snaps: []map[string]string{m.metaSnapshot()}, loose: map[int]string{}}
	var tries []tryOp
	same := func() { s.snaps = append(s.snaps, s.snaps[len(s.snaps)-1]) }

	for len(s.entries) < 150 {
		before := len(s.entries)

		m.gen(&s.entries, &tries, "w")

		for j := before + 1; j < len(s.entries); j++ {
			same()

			s.loose[len(s.snaps)-1] = strings.Join(s.entries[before:], "\n")
		}

		if len(s.entries) > before {
			s.snaps = append(s.snaps, m.metaSnapshot())
		}

		if m.r.Intn(25) == 0 {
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

// between returns the entries between which the metadata must be, if the core had finished all up to line lastLine:
// the last explicit commit, and the entry that the cut interrupted.
func (s *crashScript) between(lastLine int) (lo, done, hi int) {
	lineOf := lineNumbers(s.entries)

	for k, e := range s.entries {
		if lineOf[k+1] > lastLine {
			break
		}

		done = k + 1

		if e == "commit" {
			lo = done
		}
	}

	return lo, done, min(done+1, len(s.entries))
}

// closest compares got with what the metadata may be after entries lo to hi: nil if it's one of those, else what
// differs from the closest.
func (s *crashScript) closest(got map[string]string, lo, hi int) (best []string) {
	for k := hi; k >= lo; k-- {
		d := diffMeta(s.snaps[k], got)

		if text, ok := s.loose[k]; ok && len(d) > 0 {
			d = slices.DeleteFunc(diffMeta(s.snaps[k+1], got), func(x string) bool {
				path := strings.TrimPrefix(strings.TrimPrefix(x, "missing "), "unexpected ")
				path, _, _ = strings.Cut(path, ": got ")

				return strings.Contains(text, path)
			})
		}

		if len(d) == 0 {
			return nil
		}

		if best == nil || len(d) < len(best) {
			best = d
		}
	}

	return
}

// cut runs a script on a copy of the image twice, the second time with a power cut at a random write. It returns the
// last line that was done, and where the cut was.
func (c *crashTest) cut(t *testing.T, round int, sfile, img string) (lastLine int, where string) {
	copyFile(t, c.base, img)

	_, se, code := walkerRun(c.walker, []string{"E4_REPORT_WRITES=1"}, "-w", img, "run", sfile)
	wm := writesRe.FindStringSubmatch(se)

	if code != 0 || wm == nil {
		t.Fatalf("round %d: the uncut run: exit %d\n%s", round, code, tail(se))
	}

	total, _ := strconv.Atoi(wm[1])
	// (the cut comes instead of the write after this one: there has to be one. The commits that
	// the time brings make the number of writes differ a little from run to run.)
	cut := 1 + rand.New(rand.NewSource(c.seed+int64(round))).Intn(max(1, total-5))

	copyFile(t, c.base, img)

	out, se, code := walkerRun(c.walker, []string{"E4_TRACE_LINES=1", fmt.Sprintf("E4_CRASH_AFTER_WRITES=%d", cut),
		fmt.Sprintf("E4_CRASH_SEED=%d", round+1)}, "-w", img, "run", sfile)

	if code != 99 {
		t.Fatalf("round %d: cut at write %d of %d: exit %d, want the cut (99)\n%s", round, cut, total, code, tail(se))
	}

	for _, l := range strings.Split(out, "\n") {
		if n, ok := strings.CutPrefix(l, "@ "); ok {
			lastLine, _ = strconv.Atoi(n)
		}
	}

	return lastLine, fmt.Sprintf("write %d of %d", cut, total)
}

// replays has the core and e2fsck replay the journal of an image, and returns the tree, which must be the same.
func (c *crashTest) replays(t *testing.T, img, what string) ext4img.Tree {
	linux := img + "-linux"

	copyFile(t, img, linux)

	ro := walkImage(t, c.walker, 0, img)
	nothing := writeScript(t, filepath.Join(c.work, "nothing.txt"))

	if _, se, code := walkerRun(c.walker, nil, "-w", img, "run", nothing); code != 0 {
		t.Fatalf("%s: the read-write mount after the cut: exit %d\n%s", what, code, tail(se))
	}

	fsck(t, img, what+", replayed by the core")

	rw := walkImage(t, c.walker, 0, img)

	treesEqual(t, what+": read-only vs read-write mount", ro, rw, false)

	// (a volume of one group has no backup of the superblock: if the cut tore it, only the core can go on)
	info, _ := exec.Command("dumpe2fs", linux).CombinedOutput()

	if strings.Contains(string(info), "Superblock checksum does not match") && !strings.Contains(string(info), "Backup superblock") {
		t.Logf("%s: the superblock is torn, and there's no backup", what)
		copyFile(t, img, linux)
	}

	if out, err := exec.Command("e2fsck", "-fy", linux).CombinedOutput(); err != nil {
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() > 1 {
			t.Fatalf("%s: e2fsck -fy: %v\n%s", what, err, tail(string(out)))
		}
	}

	fsck(t, linux, what+", replayed by e2fsck")
	treesEqual(t, what+": the core's replay vs e2fsck's", rw, walkImage(t, c.walker, 0, linux), true)

	if !keepWork() {
		os.Remove(linux)
	}

	return rw
}

func (c *crashTest) round(t *testing.T, round int) {
	script := newCrashScript(c.model.clone(rand.New(rand.NewSource(c.seed*1000 + int64(round)))))
	sfile := writeScript(t, filepath.Join(c.work, fmt.Sprintf("round%d.txt", round)), script.entries...)
	img := filepath.Join(c.work, fmt.Sprintf("round%d.img", round))
	lastLine, where := c.cut(t, round, sfile, img)
	lo, done, hi := script.between(lastLine)
	what := fmt.Sprintf("round %d (cut at %s, after entry %d of %d; %s)", round, where, done, len(script.entries), sfile)

	tree := c.replays(t, img, what)
	got := map[string]string{}

	for path, e := range tree {
		if _, ok := c.orig[path]; !ok {
			got[path] = metaOf(e)
		}
	}

	if d := script.closest(got, lo, hi); d != nil {
		t.Errorf("%s: the metadata is no model state after entries %d..%d; closest:\n  %s", what, lo, hi,
			strings.Join(d[:min(15, len(d))], "\n  "))
	}

	for path, o := range c.orig {
		g := tree[path]

		if g == nil || g.Typ != o.Typ || (o.Typ != 'd' && (g.Content != o.Content || g.Size != o.Size)) {
			t.Errorf("%s: original %s changed", what, path)
		}
	}

	if t.Failed() {
		t.FailNow()
	}

	if !keepWork() {
		os.Remove(img)
	}
}
