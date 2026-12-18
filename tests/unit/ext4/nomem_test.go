// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

// Allocation failures: the model's random scripts run as "try" lines while one allocation in
// 8 to 64 fails, as the driver's do under Driver Verifier's low-resources simulation, and the
// disk is pulled at the end (a commit, then nothing more). An operation that fails may fail
// anywhere inside its transaction, and what it changed before the failure is committed with
// the rest: so it must leave nothing a crash could turn into damage. The core's read-write
// mount (journal replayed, orphans finished) must leave an image e2fsck -fn finds clean, and
// so must a clean unmount when the disk isn't pulled.

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

func TestNoMem(t *testing.T) {
	walker := e4walk(t)
	names := map[string]bool{"default": true, "1k": true, "ext3": true, "bigalloc": true, "inline_data": true,
		"htree-4k": true, "ea_inode": true, "quota": true}
	rounds := 16
	if v, err := strconv.Atoi(os.Getenv("NOMEM_TEST_ROUNDS")); err == nil && v > 0 {
		rounds = v
	}
	srcRoot := t.TempDir()
	var st syscall.Statfs_t
	if err := syscall.Statfs(srcRoot, &st); err == nil && st.Type != 0x01021994 && os.Getenv("CRASH_TEST_ON_DISK") == "" {
		t.Skipf("%s isn't a tmpfs: point TMPDIR at one (or set CRASH_TEST_ON_DISK=1)", srcRoot)
	}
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
				work = filepath.Join(keep, "nomem-"+p.Name)
				os.RemoveAll(work)
				os.MkdirAll(work, 0755)
			}
			base := filepath.Join(work, "base.img")
			if err := ext4img.Build(p, srcs[p.SourceKey()], base); err != nil {
				t.Fatal(err)
			}
			orig := walkImage(t, walker, 0, base)
			seed := int64(7000 + i)
			if v, err := strconv.ParseInt(os.Getenv("WRITE_TEST_SEED"), 10, 64); err == nil {
				seed += v * 7919
			}
			m := initModelForImage(p, base, orig, seed)
			m.root.children["w"] = newDir(0755)
			sfile := filepath.Join(work, "mkdir.txt")
			os.WriteFile(sfile, []byte("mkdir w 755\n"), 0644)
			if _, se, code := walkerRun(walker, nil, "-w", base, "run", sfile); code != 0 {
				t.Fatalf("mkdir w: exit %d\n%s", code, tail(se))
			}
			for round := 0; round < rounds; round++ {
				runNoMemRound(t, walker, work, base, empty, m, seed, round)
			}
		})
	}
}

func runNoMemRound(t *testing.T, walker, work, base, empty string, m *model, seed int64, round int) {
	r := rand.New(rand.NewSource(seed*1000 + int64(round)))
	rm := m.clone(r)
	every := []int{8, 16, 32, 64}[r.Intn(4)]
	pull := r.Intn(4) != 0
	sc := []string{fmt.Sprintf("nomem %d %d", every, r.Uint32())}
	var tries []tryOp
	for len(sc) < 300 {
		before := len(sc)
		rm.gen(&sc, &tries, "w")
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
		sc = append(sc, "try commit", "crash")
	} else {
		for path := range rm.held {
			sc = append(sc, "try release "+path)
		}
	}
	sfile := filepath.Join(work, fmt.Sprintf("nomem%d.txt", round))
	os.WriteFile(sfile, []byte(strings.Join(sc, "\n")+"\n"), 0644)
	img := filepath.Join(work, fmt.Sprintf("nomem%d.img", round))
	copyFile(base, img)
	what := fmt.Sprintf("round %d (one allocation in %d fails, pulled %v; %s)", round, every, pull, sfile)
	out, se, code := walkerRun(walker, []string{"E4_TRACE_LINES=1"}, "-q", "-w", img, "run", sfile)
	if code != 0 && !(code == 1 && !pull && strings.Contains(se, "unmount:")) {
		t.Fatalf("%s: exit %d\n%s", what, code, tail(se))
	}
	tried := strings.Count(out, "try ")
	ro := strings.Index(out, " ROFS\n")
	roAt := "never"
	if ro >= 0 {
		roAt = fmt.Sprintf("after %d lines", strings.Count(out[:ro], "try ")-1)
	}
	t.Logf("%s: %d of %d lines failed; read-only %s", what, tried-strings.Count(out, " OK\n"), tried, roAt)
	if _, se, code := walkerRun(walker, nil, "-w", img, "run", empty); code != 0 {
		t.Fatalf("%s: the read-write mount afterwards: exit %d\n%s", what, code, tail(se))
	}
	fsck(t, img, what+", mounted read-write again by the core")
	if os.Getenv("WRITE_TEST_KEEP") == "" {
		os.Remove(img)
		os.Remove(sfile)
	}
}
