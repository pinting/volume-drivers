// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/suites/fs"
)

func init() {
	harness.Register(harness.Test{
		ID:     "B4",
		Name:   "btrfs-features",
		OnlyFS: "btrfs",
		Run:    features,
		Title:  "what Btrfs is used for: subvolumes, snapshots (writable and read-only), reflinks, compression, balance and scrub from Windows",
	})

	harness.Register(harness.Test{
		ID:     "B6",
		Name:   "btrfs-full",
		OnlyFS: "btrfs",
		Run:    full,
		Title:  "the volume is filled up and emptied, several times: no wedge at \"disk full\", deleting works, and it stays consistent",
	})

	harness.Register(harness.Test{
		ID:     "B10",
		Name:   "btrfs-stress",
		OnlyFS: "btrfs",
		Run:    stress,
		Title:  "writers against a model in a subvolume, with clones, and snapshots taken and checked on the way; then several writers at \"disk full\", plain and compressed: nothing is lost, it stays consistent",
	})

	harness.Register(harness.Test{
		ID:     "B11",
		Name:   "btrfs-compression",
		OnlyFS: "btrfs",
		Run:    compression,
		Title:  "compression when the free space is in small pieces, compression by the property alone, and FSCTL_GET_RETRIEVAL_POINTERS; Linux reads it all",
	})
}

// ---- Btrfs' own features ----

func features(c *harness.Ctx) {
	text := bytes.Repeat([]byte("the same line again and again, which compresses well\n"), 40000)
	files := image.Files{"big.bin": pattern.Bytes(c.Seed, 7100, 5*mib+123), "text.txt": text}
	v := c.NewVolume(harness.VolumeSpec{ID: "b4", Size: 700 * mib, HostFiles: files})
	l := v.Letter
	want := files.Tree()

	// a subvolume, and a writable and a read-only snapshot of it: each keeps its own files
	btrtest(c, "subvol", l+`:\ work`)
	c.MustRunPS(fmt.Sprintf(`Copy-Item %[1]s:\big.bin %[1]s:\work\a.bin; Copy-Item %[1]s:\text.txt %[1]s:\work\b.txt`, l), 5*time.Minute)
	btrtest(c, "snapshot", fmt.Sprintf(`%[1]s:\work %[1]s:\ snap`, l))
	btrtest(c, "snapshot", fmt.Sprintf(`%[1]s:\work %[1]s:\ frozen ro`, l))

	out := c.RunPS(fmt.Sprintf(`
[IO.File]::WriteAllText('%[1]s:\work\a.bin', 'changed')
Remove-Item %[1]s:\work\b.txt
[IO.File]::WriteAllText('%[1]s:\snap\c.txt', 'in the snapshot')
try { [IO.File]::WriteAllText('%[1]s:\frozen\c.txt', 'x'); 'WROTE' } catch { 'REFUSED' }
try { [IO.File]::Delete('%[1]s:\frozen\b.txt'); 'DELETED' } catch { 'REFUSED' }
`, l), 5*time.Minute).Stdout

	c.Expect(strings.Count(out, "REFUSED") == 2, "B4: the read-only snapshot took changes: %s", out)

	a, b := want["big.bin"], want["text.txt"]
	want["work/a.bin"] = image.BytesSHA256([]byte("changed"))
	want["snap/a.bin"], want["snap/b.txt"] = a, b
	want["snap/c.txt"] = image.BytesSHA256([]byte("in the snapshot"))
	want["frozen/a.bin"], want["frozen/b.txt"] = a, b

	// a clone: the file it was made from doesn't change with it
	btrtest(c, "reflink", fmt.Sprintf(`%[1]s:\big.bin %[1]s:\clone.bin`, l))
	c.Expect(c.HashFile(v.Path("clone.bin")) == a, "B4: the clone differs")
	c.MustRunPS(fmt.Sprintf(`$f = [IO.File]::OpenWrite('%s:\clone.bin'); $f.Position = 1000000; $f.Write((New-Object byte[] 500000), 0, 500000); $f.Close()`, l), 5*time.Minute)

	cl := bytes.Clone(files["big.bin"])

	copy(cl[1000000:], make([]byte, 500000))

	want["clone.bin"] = image.BytesSHA256(cl)

	// compression: the file takes less space (not a copy: Windows 11 shares the original's extents)
	c.MustRunPS(fmt.Sprintf(`New-Item -ItemType Directory %s:\packed | Out-Null`, l), time.Minute)
	btrtest(c, "compress", l+`:\packed`)
	c.MustRunPS(fmt.Sprintf(`[IO.File]::WriteAllBytes('%[1]s:\packed\text.txt', [IO.File]::ReadAllBytes('%[1]s:\text.txt')); Write-VolumeCache %[1]s`, l), 5*time.Minute)

	want["packed/text.txt"] = b
	m := regexp.MustCompile(`size=(\d+)/(\d+)/(\d+)/(\d+)`).FindStringSubmatch(btrtest(c, "info", l+`:\packed\text.txt`))

	c.Expect(m != nil, "B4: no sizes")

	sum := 0

	for _, s := range m[1:] {
		n, _ := strconv.Atoi(s)
		sum += n
	}

	c.Expect(sum < len(text)/4, "B4: the compressed file takes %d bytes of %d", sum, len(text))

	// one snapshot goes again, everything is moved, and all checksums are right
	c.MustRunPS(fmt.Sprintf(`Remove-Item -Recurse -Force %s:\snap`, l), 5*time.Minute)

	for _, n := range []string{"a.bin", "b.txt", "c.txt"} {
		delete(want, "snap/"+n)
	}

	btrtest(c, "balance", l)
	expectClean(c, v.Letter, "in the end")
	verify(c, v, want, "B4")
}

// ---- disk full ----

func full(c *harness.Ctx) {
	tree := c.PushTree()
	v := c.NewVolume(harness.VolumeSpec{ID: "b6", Size: 500 * mib, HostFiles: image.Files{"kept.bin": pattern.Bytes(c.Seed, 7200, 2*mib)}})
	kept := c.HashFile(v.Path("kept.bin"))
	fillRE := regexp.MustCompile(`FILL bytes=(\d+)`)
	first := 0

	for i := 0; i < 4; i++ {
		m := fillRE.FindStringSubmatch(btrtest(c, "fill", v.Path("fill.bin")))
		n, _ := strconv.Atoi(m[1])
		// and small files, whose data is kept with the metadata
		out := c.MustRunPS(fmt.Sprintf(`
$n = 0
New-Item -ItemType Directory -Force '%[1]s:\small' | Out-Null
try { for (; $n -lt 3000; $n++) { [IO.File]::WriteAllText("%[1]s:\small\$n.txt", 'x' * 900) } } catch { }
"SMALL=$n"
Remove-Item '%[1]s:\fill.bin' -ErrorAction Stop
Remove-Item -Recurse -Force '%[1]s:\small' -ErrorAction Stop
Write-VolumeCache %[1]s
Start-Sleep 5
"FREE=" + (Get-PSDrive %[1]s).Free`, v.Letter), 20*time.Minute)

		c.Logf("B6 round %d: %d MiB written, then %s", i+1, n>>20, strings.Join(strings.Fields(out), " "))

		if i == 0 {
			first = n

			c.Expect(n > 200*mib, "B6: full after %d MiB of 500", n>>20)
		}

		c.Expect(n > first*8/10, "B6 round %d: full after %d MiB, %d MiB the first time", i+1, n>>20, first>>20)
		c.Expect(c.HashFile(v.Path("kept.bin")) == kept, "B6: another file changed")
	}

	c.CopyTree(v.Letter, "tree")
	verify(c, v, image.Merge(tree.Prefixed("tree"), image.Tree{"kept.bin": kept}), "B6")
}

// ---- stress ----

func stress(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b10", Size: 1 << 30})
	l := v.Letter

	// writers and snapshots (btrtest checks every file and snapshot against its model), deleted again while the
	// files are written (B8 too). No balance: B8 has one during writes, and afterwards the chunks fill the 1 GiB,
	// so it ends in "disk full" - as on Linux (B4 balances).
	btrtest(c, "subvol", l+`:\ work`)
	c.MustRunPS(fmt.Sprintf(`New-Item -ItemType Directory %s:\snaps | Out-Null`, l), time.Minute)

	out := btrtest(c, "stress", fmt.Sprintf(`%[1]s:\work %[1]s:\snaps %[2]d 150 wutrdcvfs`, l, c.Seed))

	if m := regexp.MustCompile(`STRESS .*`).FindString(out); m != "" {
		c.Logf("B10: %s", m)
	}

	expectClean(c, v.Letter, "in the end")
	verify(c, v, c.HashGuestTree(l+`:\`), "B10")

	// several writers until the volume is full, twice: what each wrote stays. On a volume of its own: the snapshots
	// kept above can take most of the space.
	f := c.NewVolume(harness.VolumeSpec{ID: "b10f", Size: 1 << 30})
	l = f.Letter

	c.MustRunPS(fmt.Sprintf(`New-Item -ItemType Directory %[1]s:\full, %[1]s:\fullc | Out-Null`, l), time.Minute)

	out = btrtest(c, "fullstress", l+`:\full`)

	for _, m := range regexp.MustCompile(`FULLSTRESS round .*`).FindAllString(out, -1) {
		c.Logf("B10: %s", strings.TrimSpace(m))
	}

	// again with compression (what's written compresses to about half, so the files stay compressed)
	c.MustRunPS(fmt.Sprintf(`Remove-Item -Recurse -Force %s:\full`, l), 10*time.Minute)
	btrtest(c, "compress", l+`:\fullc`)

	out = btrtest(c, "fullstress", l+`:\fullc half`)

	for _, m := range regexp.MustCompile(`FULLSTRESS round .*`).FindAllString(out, -1) {
		c.Logf("B10: compressed: %s", strings.TrimSpace(m))
	}

	expectClean(c, f.Letter, "in the end")
	verify(c, f, c.HashGuestTree(l+`:\`), "B10")
}

// ---- compression ----

// compression writes into free space that's all in 128 KiB pieces, without a chunk left to allocate: each part
// needs one piece, not the whole write one run (flag). By the btrfs.compression property alone, the file is
// compressed, although its first 128 KiB isn't compressible (prop). The retrieval pointers of a compressed file
// and of a fragmented one hold together. Then fsx in a compressed folder.
func compression(c *harness.Ctx) {
	for _, mode := range []string{"flag", "prop"} {
		v := c.NewVolume(harness.VolumeSpec{ID: "b11" + mode[:1], Size: 512 * mib})
		out := btrtest(c, "fragcomp", v.Letter+": "+mode)

		if m := regexp.MustCompile(`FRAGCOMP files=.*`).FindString(out); m != "" {
			c.Logf("B11 %s: %s", mode, strings.TrimSpace(m))
		}

		btrtest(c, "rpointers", v.Path(`packed\big.bin`))
		btrtest(c, "rpointers", v.Path(`frag\000001`))

		if mode == "flag" {
			c.MustRunPS(harness.RenderPS(`New-Item -ItemType Directory '{{d}}' | Out-Null; & C:\opt\bin\btrfs.exe property set '{{d}}' compression zstd
if ($LASTEXITCODE) { throw 'setting the property failed' }`, map[string]string{"d": v.Path("fsx")}), time.Minute)

			fs.FsxSmall(c, v.Path("fsx"))
			fs.Fsx(c, v.Path(`fsx\large.bin`), c.Seed, 10000, 4*mib)
		}

		verify(c, v, c.HashGuestTree(v.Letter+`:\`), "B11 "+mode)
	}
}
