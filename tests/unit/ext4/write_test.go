// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

// Writing: random operation scripts run by the core (e4walk -w ... run) against an
// in-memory model, in batches over the image matrix. After every batch e2fsck -fn must
// find nothing, the core's walk must match the model and leave the image's original
// files alone, and at the end Linux's own reader (debugfs rdump) must see the same
// contents.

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

type writeProfile struct {
	ext4img.Profile
	batches, ops int
}

func initModelForImage(p ext4img.Profile, img string, orig ext4img.Tree, seed int64) *model {
	bs := 4096
	for k, a := range p.Mkfs {
		if a == "-b" {
			bs, _ = strconv.Atoi(p.Mkfs[k+1])
		}
	}
	m := &model{
		root: newDir(0755), r: rand.New(rand.NewSource(seed)), bs: bs,
		maxData: int64(p.SizeMB) << 20 / 4, held: map[string]*mnode{},
		nameMax: 255, xattrs: true, slowLnk: min(bs-1, 3000), devices: true,
	}
	m.root.foreign = true
	feat, _ := exec.Command("dumpe2fs", "-h", img).CombinedOutput()
	m.extents = strings.Contains(string(feat), " extent")
	m.nsec = !regexp.MustCompile(`Inode size:\s+128\n`).Match(feat)
	m.project = strings.Contains(string(feat), " project")
	for path, e := range orig {
		if e.Typ != 'd' || strings.Count(path, "/") > 1 {
			continue
		}
		d := m.root
		for _, part := range strings.Split(path, "/") {
			c := d.children[part]
			if c == nil {
				c = newDir(e.Perm)
				c.foreign = true
				d.children[part] = c
			}
			d = c
		}
	}
	return m
}

func TestWrites(t *testing.T) {
	walker := e4walk(t)
	srcRoot := t.TempDir()
	srcs := map[string]string{}
	var profiles []writeProfile
	for _, p := range ext4img.Profiles() {
		wp := writeProfile{p, 4, 250}
		switch p.Name {
		case "mmp":
			wp.batches = 2 // every read-write mount waits for the MMP interval
		case "64k":
			wp.ops = 150
		}
		profiles = append(profiles, wp)
	}
	for _, p := range profiles {
		if _, ok := srcs[p.SourceKey()]; !ok {
			dir := filepath.Join(srcRoot, p.SourceKey())
			if err := ext4img.MakeSource(dir, p.O); err != nil {
				t.Fatal(err)
			}
			srcs[p.SourceKey()] = dir
		}
	}
	for i, p := range profiles {
		i, p := i, p
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()
			work := t.TempDir()
			if keep := os.Getenv("WRITE_TEST_KEEP"); keep != "" {
				work = filepath.Join(keep, p.Name)
				os.RemoveAll(work)
				os.MkdirAll(work, 0755)
			}
			img := filepath.Join(work, "fs.img")
			if err := ext4img.Build(p.Profile, srcs[p.SourceKey()], img); err != nil {
				t.Fatal(err)
			}
			orig := walkImage(t, walker, p.Sector, img)
			seed := int64(1000 + i)
			if v, err := strconv.ParseInt(os.Getenv("WRITE_TEST_SEED"), 10, 64); err == nil {
				seed += v * 7919
			}
			if v, err := strconv.Atoi(os.Getenv("WRITE_TEST_SCALE")); err == nil && v > 0 {
				p.batches *= v
			}
			m := initModelForImage(p.Profile, img, orig, seed)
			base := "w"
			m.root.children[base] = newDir(0755)
			script0 := []string{"mkdir w 755"}
			for b := 0; b < p.batches; b++ {
				sc := script0
				script0 = nil
				var tries []tryOp
				for len(sc) < p.ops {
					m.gen(&sc, &tries, base)
				}
				for path := range m.held {
					sc = append(sc, "release "+path)
				}
				for path, n := range m.held {
					delete(m.held, path)
					if n.names == 0 && !m.isHeld(n) {
						m.used -= int64(len(n.data))
					}
				}
				sfile := filepath.Join(work, fmt.Sprintf("batch%d.txt", b))
				if os.Getenv("WRITE_TEST_KEEP") != "" {
					copyFile(img, filepath.Join(work, fmt.Sprintf("before%d.img", b)))
				}
				os.WriteFile(sfile, []byte(strings.Join(sc, "\n")+"\n"), 0644)
				args := []string{"-w", img, "run", sfile}
				if p.Sector != 0 {
					args = append([]string{"-s", strconv.Itoa(p.Sector)}, args...)
				}
				out, err := exec.Command(walker, args...).Output()
				if err != nil {
					msg := ""
					if ee, ok := err.(*exec.ExitError); ok {
						msg = string(ee.Stderr)
					}
					t.Fatalf("batch %d: %v\n%s\nscript: %s", b, err, tail(msg), sfile)
				}
				settle(t, sc, tries, string(out))
				fsck(t, img, fmt.Sprintf("batch %d (%s)", b, sfile))
				checkTree(t, walkImage(t, walker, p.Sector, img), orig, m.manifest())
				if t.Failed() {
					t.Fatalf("after batch %d (%s)", b, sfile)
				}
			}
			checkLinux(t, img, base, m)
		})
	}
}
