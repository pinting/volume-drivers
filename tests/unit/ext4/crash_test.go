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
	"strconv"
	"strings"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

var writesRe = regexp.MustCompile(`(?m)^writes (\d+)$`)

func TestCrash(t *testing.T) {
	walker := e4walk(t)
	names := map[string]bool{"default": true, "1k": true, "ext3": true, "bigalloc": true, "inline_data": true,
		"meta_bg": true, "htree-4k": true, "casefold": true, "ea_inode": true, "32bit-nocsum": true, "inode128": true, "quota": true, "quota-ea": true}
	rounds := 12
	if v, err := strconv.Atoi(os.Getenv("CRASH_TEST_ROUNDS")); err == nil && v > 0 {
		rounds = v
	}
	srcRoot := sources(t)
	needsMemory(t)
	srcs := map[string]string{}
	var profiles []ext4img.Profile
	for _, p := range ext4img.Profiles() {
		if !names[p.Name] {
			continue
		}
		profiles = append(profiles, p)
		if _, ok := srcs[p.SourceKey()]; !ok {
			dir := filepath.Join(srcRoot, p.SourceKey())
			if err := ext4img.MakeSource(dir, p.O); err != nil {
				t.Fatal(err)
			}
			srcs[p.SourceKey()] = dir
		}
	}
	empty := filepath.Join(srcRoot, "empty.txt")
	os.WriteFile(empty, nil, 0644)
	for i, p := range profiles {
		i, p := i, p
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()
			work := t.TempDir()
			if keep := os.Getenv("WRITE_TEST_KEEP"); keep != "" {
				work = filepath.Join(keep, "crash-"+p.Name)
				os.RemoveAll(work)
				os.MkdirAll(work, 0755)
			}
			base := filepath.Join(work, "base.img")
			if err := ext4img.Build(p, srcs[p.SourceKey()], base); err != nil {
				t.Fatal(err)
			}
			orig := walkImage(t, walker, 0, base)
			seed := int64(5000 + i)
			if v, err := strconv.ParseInt(os.Getenv("WRITE_TEST_SEED"), 10, 64); err == nil {
				seed += v * 7919
			}
			m := initModelForImage(p, base, orig, seed)
			m.root.children["w"] = newDir(0755)

			// a first batch without a cut fills the tree; its tries settle the model
			sc := []string{"mkdir w 755"}
			var tries []tryOp
			for len(sc) < 200 {
				m.gen(&sc, &tries, "w")
			}
			for path := range m.held {
				sc = append(sc, "release "+path)
			}
			m.held = map[string]*mnode{}
			sfile := filepath.Join(work, "fill.txt")
			os.WriteFile(sfile, []byte(strings.Join(sc, "\n")+"\n"), 0644)
			out, se, code := walkerRun(walker, nil, "-w", base, "run", sfile)
			if code != 0 {
				t.Fatalf("fill: exit %d\n%s", code, tail(se))
			}
			settle(t, sc, tries, out)
			fsck(t, base, "the fill batch")

			for round := 0; round < rounds; round++ {
				runCrashRound(t, walker, work, base, empty, orig, m, seed, round)
			}
		})
	}
}

func runCrashRound(t *testing.T, walker, work, base, empty string, orig ext4img.Tree, m *model, seed int64, round int) {
	rm := m.clone(rand.New(rand.NewSource(seed*1000 + int64(round))))
	sc := []string{}
	var tries []tryOp
	snaps := []map[string]string{rm.metaSnapshot()}
	loose := map[int]string{}
	for len(sc) < 150 {
		before := len(sc)
		rm.gen(&sc, &tries, "w")
		for j := before + 1; j < len(sc); j++ {
			snaps = append(snaps, snaps[len(snaps)-1])
			loose[len(snaps)-1] = strings.Join(sc[before:], "\n")
		}
		if len(sc) > before {
			snaps = append(snaps, rm.metaSnapshot())
		}
		if rm.r.Intn(25) == 0 {
			sc = append(sc, "commit")
			snaps = append(snaps, snaps[len(snaps)-1])
		}
	}
	for path := range rm.held {
		sc = append(sc, "release "+path)
		snaps = append(snaps, snaps[len(snaps)-1])
	}
	sfile := filepath.Join(work, fmt.Sprintf("round%d.txt", round))
	os.WriteFile(sfile, []byte(strings.Join(sc, "\n")+"\n"), 0644)
	lineOf := map[int]int{}
	ln := 0
	for k, s := range sc {
		ln += strings.Count(s, "\n") + 1
		lineOf[k+1] = ln
	}

	img := filepath.Join(work, fmt.Sprintf("round%d.img", round))
	copyFile(base, img)
	_, se, code := walkerRun(walker, []string{"E4_REPORT_WRITES=1"}, "-w", img, "run", sfile)
	wm := writesRe.FindStringSubmatch(se)
	if code != 0 || wm == nil {
		t.Fatalf("round %d: the uncut run: exit %d\n%s", round, code, tail(se))
	}
	total, _ := strconv.Atoi(wm[1])
	// (the cut comes instead of the write after this one: there has to be one. The commits that
	// the time brings make the number of writes differ a little from run to run.)
	cut := 1 + rand.New(rand.NewSource(seed+int64(round))).Intn(max(1, total-5))

	copyFile(base, img)
	out, se, code := walkerRun(walker, []string{"E4_TRACE_LINES=1", fmt.Sprintf("E4_CRASH_AFTER_WRITES=%d", cut),
		fmt.Sprintf("E4_CRASH_SEED=%d", round+1)}, "-w", img, "run", sfile)
	if code != 99 {
		t.Fatalf("round %d: cut at write %d of %d: exit %d, want the cut (99)\n%s", round, cut, total, code, tail(se))
	}
	lastLine := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "@ ") {
			lastLine, _ = strconv.Atoi(l[2:])
		}
	}
	done := 0
	for k := 1; k <= len(sc); k++ {
		if lineOf[k] <= lastLine {
			done = k
		}
	}
	lo := 0
	for k := 1; k <= done; k++ {
		if sc[k-1] == "commit" {
			lo = k
		}
	}
	hi := min(done+1, len(sc))
	what := fmt.Sprintf("round %d (cut at write %d of %d, after entry %d of %d; %s)", round, cut, total, done, len(sc), sfile)

	linux := filepath.Join(work, fmt.Sprintf("round%d-linux.img", round))
	copyFile(img, linux)
	ro := walkImage(t, walker, 0, img)
	if _, se, code := walkerRun(walker, nil, "-w", img, "run", empty); code != 0 {
		t.Fatalf("%s: the read-write mount after the cut: exit %d\n%s", what, code, tail(se))
	}
	fsck(t, img, what+", replayed by the core")
	rw := walkImage(t, walker, 0, img)
	treesEqual(t, what+": read-only vs read-write mount", ro, rw, false)

	// (a volume of one group has no backup of the superblock: if the cut tore it, only the core can go on)
	info, _ := exec.Command("dumpe2fs", linux).CombinedOutput()
	torn := strings.Contains(string(info), "Superblock checksum does not match") && !strings.Contains(string(info), "Backup superblock")
	if torn {
		t.Logf("%s: the superblock is torn, and there's no backup", what)
		copyFile(img, linux)
	}
	if out, err := exec.Command("e2fsck", "-fy", linux).CombinedOutput(); err != nil {
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() > 1 {
			t.Fatalf("%s: e2fsck -fy: %v\n%s", what, err, tail(string(out)))
		}
	}
	fsck(t, linux, what+", replayed by e2fsck")
	treesEqual(t, what+": the core's replay vs e2fsck's", rw, walkImage(t, walker, 0, linux), true)

	got := map[string]string{}
	for path, e := range rw {
		if _, ok := orig[path]; !ok {
			got[path] = metaOf(e)
		}
	}
	var best []string
	match := false
	for k := hi; k >= lo; k-- {
		d := diffMeta(snaps[k], got)
		if text, ok := loose[k]; ok && len(d) > 0 {
			var rest []string
			for _, x := range diffMeta(snaps[k+1], got) {
				path := strings.TrimPrefix(strings.TrimPrefix(x, "missing "), "unexpected ")
				if i := strings.Index(path, ": got "); i >= 0 {
					path = path[:i]
				}
				if !strings.Contains(text, path) {
					rest = append(rest, x)
				}
			}
			d = rest
		}
		if len(d) == 0 {
			match = true
			break
		}
		if best == nil || len(d) < len(best) {
			best = d
		}
	}
	if !match {
		if len(best) > 15 {
			best = best[:15]
		}
		t.Errorf("%s: the metadata is no model state after entries %d..%d; closest:\n  %s", what, lo, hi,
			strings.Join(best, "\n  "))
	}
	for path, o := range orig {
		g := rw[path]
		if g == nil || g.Typ != o.Typ || (o.Typ != 'd' && (g.Content != o.Content || g.Size != o.Size)) {
			t.Errorf("%s: original %s changed", what, path)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	if os.Getenv("WRITE_TEST_KEEP") == "" {
		os.Remove(img)
		os.Remove(linux)
	}
}
