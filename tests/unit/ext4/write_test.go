// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"path/filepath"
	"strconv"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

// These tests run scripts of random operations using the core (e4walk -w ... run), and compare the
// results with a model in memory. They do several batches for each of the images. After each batch
// e2fsck -fn mustn't find any errors, and the core has to see the same contents as the model, with
// the image's original files unchanged. At the end Linux's own code (debugfs rdump) also has to see
// the same.

// writeTest contains an image that scripts write to, and the model of what's on it.
type writeTest struct {
	walker   string
	profile  ext4img.Profile
	work     string
	img      string
	original ext4img.Tree // contents before adding the model's files
	model    *model
}

func TestWrites(t *testing.T) {
	pt := newProfileTests(t)

	for i, p := range ext4img.ListProfiles() {
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()

			batches, operations := 4, 250

			switch p.Name {
			case "mmp":
				batches = 2 // only two, as each read-write mount has to wait for the MMP interval
			case "64k":
				operations = 150
			}

			w := &writeTest{walker: pt.walker, profile: p, work: createWorkDir(t, p.Name)}
			w.img = filepath.Join(w.work, "fs.img")
			w.original = pt.createImage(t, p, w.img)
			w.model = newModel(p, w.img, w.original, getSeed(1000+i))
			w.model.root.children["w"] = newFolder(0o755)

			for batch := range batches * getEnvInt("WRITE_TEST_SCALE", 1) {
				w.runBatch(t, batch, operations)
			}

			checkLinux(t, w.img, "w", w.model)
		})
	}
}

func (w *writeTest) runBatch(t *testing.T, batch, operations int) {
	t.Helper()

	var script []string
	var tries []tryOp

	if batch == 0 {
		script = append(script, "mkdir w 755")
	}

	for len(script) < operations {
		w.model.generate(&script, &tries, "w")
	}

	w.model.releaseAll(&script)

	if keepsWork() {
		copyFile(t, w.img, filepath.Join(w.work, fmt.Sprintf("before%d.img", batch)))
	}

	file := writeScript(t, filepath.Join(w.work, fmt.Sprintf("batch%d.txt", batch)), script...)
	sector := strconv.Itoa(max(w.profile.Sector, 512))
	stdout, stderr, code := runWalker(w.walker, nil, "-s", sector, "-w", w.img, "run", file)

	if code != 0 {
		t.Fatalf("batch %d: exit %d\n%s\nscript: %s", batch, code, getTail(stderr), file)
	}

	settleTries(t, script, tries, stdout)
	checkImage(t, w.img, fmt.Sprintf("batch %d (%s)", batch, file))
	checkTree(t, walkImage(t, w.walker, w.profile.Sector, w.img), w.original, w.model.createManifest())

	if t.Failed() {
		t.Fatalf("after batch %d (%s)", batch, file)
	}
}
