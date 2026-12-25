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
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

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
	pt := newProfileTests(t)

	for i, p := range ext4img.ListProfiles() {
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()

			batches, ops := 4, 250

			switch p.Name {
			case "mmp":
				batches = 2 // every read-write mount waits for the MMP interval
			case "64k":
				ops = 150
			}

			batches *= envInt("WRITE_TEST_SCALE", 1)
			work := workDir(t, p.Name)
			img := filepath.Join(work, "fs.img")
			orig := pt.image(t, p, img)
			m := initModelForImage(p, img, orig, seedFrom(1000+i))
			m.root.children["w"] = newDir(0755)
			sc := []string{"mkdir w 755"}

			for b := range batches {
				var tries []tryOp

				for len(sc) < ops {
					m.gen(&sc, &tries, "w")
				}

				m.releaseAll(&sc)

				if keepWork() {
					copyFile(t, img, filepath.Join(work, fmt.Sprintf("before%d.img", b)))
				}

				sfile := writeScript(t, filepath.Join(work, fmt.Sprintf("batch%d.txt", b)), sc...)
				out, se, code := walkerRun(pt.walker, nil, "-s", strconv.Itoa(max(p.Sector, 512)), "-w", img, "run", sfile)

				if code != 0 {
					t.Fatalf("batch %d: exit %d\n%s\nscript: %s", b, code, tail(se), sfile)
				}

				settle(t, sc, tries, out)
				fsck(t, img, fmt.Sprintf("batch %d (%s)", b, sfile))
				checkTree(t, walkImage(t, pt.walker, p.Sector, img), orig, m.manifest())

				if t.Failed() {
					t.Fatalf("after batch %d (%s)", b, sfile)
				}

				sc = nil
			}

			checkLinux(t, img, "w", m)
		})
	}
}
