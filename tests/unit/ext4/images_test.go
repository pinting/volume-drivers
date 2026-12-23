// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

func TestImages(t *testing.T) {
	walker := e4walk(t)
	srcs := map[string]string{}
	srcRoot := t.TempDir()
	for _, p := range ext4img.Profiles() {
		p := p
		t.Run(p.Name, func(t *testing.T) {
			dir, ok := srcs[p.SourceKey()]
			if !ok {
				dir = filepath.Join(srcRoot, p.SourceKey())
				if err := ext4img.MakeSource(dir, p.O); err != nil {
					t.Fatal(err)
				}
				srcs[p.SourceKey()] = dir
			}
			want := expect(t, dir)
			img := filepath.Join(t.TempDir(), "fs.img")
			if err := ext4img.Build(p, dir, img); err != nil {
				t.Fatal(err)
			}
			if adjust := adjusts[p.Name]; adjust != nil {
				adjust(t, img, want)
			}
			wargs := []string{img, "walk"}
			if p.Sector != 0 {
				wargs = []string{"-s", strconv.Itoa(p.Sector), img, "walk"}
			}
			out, err := exec.Command(walker, wargs...).Output()
			if err != nil {
				msg := ""
				if ee, ok := err.(*exec.ExitError); ok {
					msg = string(ee.Stderr)
				}
				t.Fatalf("e4walk: %v\n%s", err, tail(msg))
			}
			got := parse(t, string(out))
			// entries the source can't predict exactly (made by debugfs)
			for _, special := range []string{"null", "sda", "bigdev"} {
				if w, ok := want[special]; ok {
					if g, ok := got[special]; ok {
						w.perm, w.uid, w.gid, w.mtime = g.perm, g.uid, g.gid, g.mtime
					}
				}
			}
			compare(t, want, got)
			if check := checks[p.Name]; check != nil {
				check(t, walker, img)
			}
		})
	}
}

// TestCorrupted flips bytes in the metadata of images and walks them: the core may
// report errors but must not crash or trip the sanitizers.
func TestCorrupted(t *testing.T) {
	walker := e4walk(t)
	src := filepath.Join(t.TempDir(), "src")
	if err := ext4img.MakeSource(src, ext4img.Opts{SmallFiles: 300}); err != nil {
		t.Fatal(err)
	}
	rounds := 60
	if s := os.Getenv("E4_FUZZ_ROUNDS"); s != "" {
		rounds, _ = strconv.Atoi(s)
	}
	for _, mk := range [][]string{nil, {"-O", "inline_data"}, {"-t", "ext2", "-b", "1024"}, {"-b", "1024", "-O", "^metadata_csum"}} {
		img := filepath.Join(t.TempDir(), "base.img")
		f, _ := os.Create(img)
		f.Truncate(64 << 20)
		f.Close()
		args := append([]string{"-F", "-q"}, mk...)
		run(t, "mkfs.ext4", append(args, "-d", src, img)...)
		exec.Command("e2fsck", "-fyD", img).Run()
		base, err := os.ReadFile(img)
		if err != nil {
			t.Fatal(err)
		}
		// metadata lives in the first few MiB and around the group starts; corrupt there
		r := rand.New(rand.NewSource(int64(len(mk))))
		for i := 0; i < rounds; i++ {
			undo := map[int]byte{}
			for k := 0; k < 1+r.Intn(20); k++ {
				off := r.Intn(4 << 20)
				if r.Intn(3) == 0 {
					off = r.Intn(len(base))
				}
				if _, ok := undo[off]; !ok {
					undo[off] = base[off]
				}
				base[off] ^= byte(1 + r.Intn(255))
			}
			bad := filepath.Join(t.TempDir(), "bad.img")
			if err := os.WriteFile(bad, base, 0o644); err != nil {
				t.Fatal(err)
			}
			for off, b := range undo {
				base[off] = b
			}
			cmd := exec.Command(walker, bad, "fuzz")
			out, err := cmd.CombinedOutput()
			if err != nil {
				keep := filepath.Join(os.TempDir(), fmt.Sprintf("e4fuzz-%d-%d.img", len(mk), i))
				os.Rename(bad, keep)
				t.Fatalf("%v round %d (image kept as %s): %v\n%s", mk, i, keep, err, tail(string(out)))
			}
			os.Remove(bad)
		}
	}
}
