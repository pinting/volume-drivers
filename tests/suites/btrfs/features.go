// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/targets/enc"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	harness.Register(harness.Test{
		ID:     "B3",
		Name:   "btrfs-own-tests",
		OnlyFS: "btrfs",
		Run:    ownTests,
		Title:  "WinBtrfs' own test program, all of it; on an encrypted volume, what passes on a plain disk must pass too",
	})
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
	harness.Register(harness.Test{
		ID:     "B8",
		Name:   "btrfs-known-bugs",
		OnlyFS: "btrfs",
		Run:    knownBugs,
		Title:  "bugs of WinBtrfs that other tests step around: logs whether they are still there",
	})
	harness.Register(harness.Test{
		ID:      "B9",
		Name:    "btrfs-power-cut",
		OnlyFS:  "btrfs",
		Run:     powerCut,
		Reboots: true,
		Title:   "power cuts with a volatile disk cache under file operations: the file system stays consistent, and what WinBtrfs has committed is there",
	})
	harness.Register(harness.Test{
		ID:      "B7",
		Name:    "btrfs-removal",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     removal,
		Reboots: true,
		Title:   "a fixed disk pulled out with Btrfs in use: it comes back with what was flushed; WinBtrfs can be uninstalled after another such removal",
	})
}

// btrtest runs the guest tool, which has to succeed, and returns its output.
func btrtest(c *harness.Ctx, command, args string) string {
	out := c.PS(fmt.Sprintf(`cmd /c "%s %s %s 2>&1"`, c.Tool("btrtest.exe"), command, args), 20*time.Minute).Stdout
	c.Expect(strings.Contains(out, strings.ToUpper(command)+"_OK"), "btrtest %s %s failed:\n%s", command, args, report.Tail(out, 2000))
	return out
}

// scrub runs a scrub and returns how many errors it found and repaired.
func scrub(c *harness.Ctx, v *harness.Volume) (errors, recovered int) {
	out := btrtest(c, "scrub", v.Letter)
	m := regexp.MustCompile(`SCRUB errors=(\d+) recovered=(\d+)`).FindStringSubmatch(out)
	c.Expect(m != nil, "scrub says:\n%s", out)
	errors, _ = strconv.Atoi(m[1])
	recovered, _ = strconv.Atoi(m[2])
	return
}

// ---- WinBtrfs' own tests ----

var ownResultRE = regexp.MustCompile(`^(.*), (PASS|FAIL)(?: \((.*)\))?$`)

// runOwnTests returns the results by "group: test" (with a number, for tests of the same name).
func runOwnTests(c *harness.Ctx, v *harness.Volume) map[string]string {
	out := c.PS(fmt.Sprintf(`cmd /c "%s %s:\ 2>&1"; "OWN_RC=$LASTEXITCODE"`, c.Tool("test.exe"), v.Letter), 40*time.Minute).Stdout
	c.Expect(strings.Contains(out, "OWN_RC=0"), "WinBtrfs' test program didn't finish on %s:\n%s", v.Enc.Name(), report.Tail(out, 2000))
	res := map[string]string{}
	seen := map[string]int{}
	group := ""
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		if g, ok := strings.CutPrefix(l, "Running test "); ok {
			group = g
		}
		if m := ownResultRE.FindStringSubmatch(l); m != nil {
			key := group + ": " + m[1]
			seen[key]++
			if n := seen[key]; n > 1 {
				key += fmt.Sprintf(" #%d", n)
			}
			res[key] = ""
			if m[2] == "FAIL" {
				res[key] = "FAIL " + m[3]
			}
		}
	}
	return res
}

// knownOwnFailures lists WinBtrfs' own tests that fail on a plain disk here, each group with the reason: NTFS
// behaviour WinBtrfs doesn't have, or what Windows' I/O manager does before WinBtrfs is asked. B3 fails on any
// other failing test, and says which of these pass now (to be taken off the list). A line ending in "*" is a
// prefix: any test it starts may fail (for a suite whose results change from run to run).
//
//go:embed own_tests_known_failures.txt
var knownOwnFailures string

func knownOwnFailureSet() (known map[string]bool, prefixes []string) {
	known = map[string]bool{}
	for _, l := range strings.Split(knownOwnFailures, "\n") {
		if l = strings.TrimSpace(l); l == "" || strings.HasPrefix(l, "#") {
			continue
		} else if p, ok := strings.CutSuffix(l, "*"); ok {
			prefixes = append(prefixes, p)
		} else {
			known[l] = true
		}
	}
	return
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// what btrfs check says is wrong with a tree (an inode's number differs from run to run)
var checkErrorRE = regexp.MustCompile(`errors? [0-9a-f]+, .*`)

// checkInodeRE: an inode btrfs check finds wrong, as "root 5 inode 260 errors 8000, ..."
var checkInodeRE = regexp.MustCompile(`root (\d+) inode (\d+) errors`)

// checkedInodeNames gives the names of (up to 8 of) the inodes btrfs check complains about, from their
// INODE_REF items, to say which of WinBtrfs' tests left them behind.
func checkedInodeNames(img, out string) []string {
	var names []string
	dumps := map[string]string{}
	for _, m := range checkInodeRE.FindAllStringSubmatch(out, 8) {
		root, ino := m[1], m[2]
		if _, ok := dumps[root]; !ok {
			r, err := hostexec.Run(nil, 0, "btrfs", "inspect-internal", "dump-tree", "-t", root, img)
			if err != nil {
				return append(names, err.Error())
			}
			dumps[root] = string(r.Stdout)
		}
		name := "?"
		lines := strings.Split(dumps[root], "\n")
		for i, l := range lines {
			if strings.Contains(l, "key ("+ino+" INODE_REF ") && i+1 < len(lines) {
				if _, n, ok := strings.Cut(lines[i+1], "name: "); ok {
					name = n
				}
				break
			}
		}
		names = append(names, fmt.Sprintf("root %s inode %s %q", root, ino, name))
	}
	return names
}

func ownTests(c *harness.Ctx) {
	checks := map[string]string{}
	run := func(id string, layer enc.Layer) map[string]string {
		v := c.NewVolume(harness.VolumeSpec{ID: id, Size: 1 << 30, NVMe: true, Enc: layer})
		res := runOwnTests(c, v)
		v.Unmount()
		v.Unplug()
		// the tests leave an inline extent behind that Linux finds too large (a bug of WinBtrfs,
		// on a plain disk as well): the volumes are compared, below, not required to be perfect
		img := v.PlainImage()
		defer os.Remove(img)
		ok, out, err := c.FS.Check(img)
		c.Must(err, "checking %s", id)
		checks[id] = strings.Join(checkErrorRE.FindAllString(out, -1), "; ")
		c.Expect(ok || checks[id] != "", "%s: btrfs check:\n%s", id, report.Tail(out, 2000))
		c.Logf("B3: %s: btrfs check: %s", id, checks[id])
		if checks[id] != "" {
			c.Logf("B3: %s: the inodes btrfs check finds wrong: %s", id, strings.Join(checkedInodeNames(img, out), "; "))
		}
		v.Done()
		return res
	}
	c.Push(filepath.Join(c.Root, "build", "btrfs", "test.exe")) // (run make build)

	plain := c.Cache("btrfs-own-tests", func() any { return run("b3p", enc.None{}) }).(map[string]string)
	passed := func(r map[string]string) (n int) {
		for _, v := range r {
			if v == "" {
				n++
			}
		}
		return
	}
	var keys []string
	for k := range plain {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	c.Logf("B3: plain disk: %d of %d tests pass", passed(plain), len(plain))
	if !c.Enc.Encrypted() {
		known, prefixes := knownOwnFailureSet()
		var unexpected, nowPass []string
		for _, k := range keys {
			if plain[k] != "" && !known[k] && !hasAnyPrefix(k, prefixes) {
				unexpected = append(unexpected, k+": "+report.Head(plain[k], 200))
			} else if plain[k] == "" && known[k] {
				nowPass = append(nowPass, k)
			}
		}
		for k := range known {
			if _, ran := plain[k]; !ran {
				c.Logf("B3: %q is on the list of known failures but didn't run", k)
			}
		}
		if len(nowPass) > 0 {
			c.Logf("B3: %d tests on the list of known failures pass now (take them off):", len(nowPass))
			for _, k := range nowPass {
				c.Logf("B3 passes now: %s", k)
			}
		}
		c.Expect(len(plain) > 1000, "only %d of WinBtrfs' tests ran", len(plain))
		c.Expect(len(unexpected) == 0, "%d of WinBtrfs' tests fail that aren't known to (%d of %d pass):\n%s", len(unexpected),
			passed(plain), len(plain), report.Head(strings.Join(unexpected, "\n"), 6000))
		return
	}
	got := run("b3e", nil)
	c.Logf("B3: %s: %d of %d tests pass", c.Enc.Name(), passed(got), len(got))
	if p, ok := checks["b3p"]; ok { // (not cached)
		c.Expect(checks["b3e"] == p || checks["b3e"] == "", "B3: btrfs check finds other errors under %s: %q; on a plain disk: %q", c.Enc.Name(), checks["b3e"], p)
	}
	worseIn := func(got map[string]string) map[string]string {
		worse := map[string]string{}
		for _, k := range keys {
			if r, ok := got[k]; plain[k] == "" && (!ok || r != "") {
				worse[k] = r
			}
		}
		return worse
	}
	bad := worseIn(got)
	if len(bad) > 0 {
		// some of them depend on timing (oplocks being broken, ChangeTime moving on): once more,
		// and what fails both times is worse
		c.Logf("B3: %d tests fail under %s that pass on a plain disk; running them all once more", len(bad), c.Enc.Name())
		again := worseIn(run("b3f", nil))
		for k := range bad {
			if _, still := again[k]; !still {
				delete(bad, k)
			}
		}
	}
	var worse []string
	for _, k := range keys {
		if r, ok := bad[k]; ok {
			worse = append(worse, k+": "+report.Head(r, 200))
		}
	}
	c.Expect(len(plain) > 1000, "WinBtrfs' test program ran %d tests only", len(plain))
	c.Expect(len(worse) == 0, "WinBtrfs' tests that pass on a plain disk and fail under %s:\n%s", c.Enc.Name(), strings.Join(worse[:min(40, len(worse))], "\n"))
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
	c.MustPS(fmt.Sprintf(`Copy-Item %[1]s:\big.bin %[1]s:\work\a.bin; Copy-Item %[1]s:\text.txt %[1]s:\work\b.txt`, l), 5*time.Minute)
	btrtest(c, "snapshot", fmt.Sprintf(`%[1]s:\work %[1]s:\ snap`, l))
	btrtest(c, "snapshot", fmt.Sprintf(`%[1]s:\work %[1]s:\ frozen ro`, l))
	out := c.PS(fmt.Sprintf(`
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
	c.Expect(c.SHA(v.Path("clone.bin")) == a, "B4: the clone differs")
	c.MustPS(fmt.Sprintf(`$f = [IO.File]::OpenWrite('%s:\clone.bin'); $f.Position = 1000000; $f.Write((New-Object byte[] 500000), 0, 500000); $f.Close()`, l), 5*time.Minute)
	cl := bytes.Clone(files["big.bin"])
	copy(cl[1000000:], make([]byte, 500000))
	want["clone.bin"] = image.BytesSHA256(cl)

	// compression: the file takes less space (not a copy: Windows 11 shares the original's extents)
	c.MustPS(fmt.Sprintf(`New-Item -ItemType Directory %s:\packed | Out-Null`, l), time.Minute)
	btrtest(c, "compress", l+`:\packed`)
	c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllBytes('%[1]s:\packed\text.txt', [IO.File]::ReadAllBytes('%[1]s:\text.txt')); Write-VolumeCache %[1]s`, l), 5*time.Minute)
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
	c.MustPS(fmt.Sprintf(`Remove-Item -Recurse -Force %s:\snap`, l), 5*time.Minute)
	for _, n := range []string{"a.bin", "b.txt", "c.txt"} {
		delete(want, "snap/"+n)
	}
	btrtest(c, "balance", l)
	if n, _ := scrub(c, v); n != 0 {
		c.Fatalf("B4: scrub found %d errors", n)
	}
	verify(c, v, want, "B4")
}

// ---- disk full ----

func full(c *harness.Ctx) {
	tree := c.PushTree()
	v := c.NewVolume(harness.VolumeSpec{ID: "b6", Size: 500 * mib, HostFiles: image.Files{"kept.bin": pattern.Bytes(c.Seed, 7200, 2*mib)}})
	kept := c.SHA(v.Path("kept.bin"))
	fillRE := regexp.MustCompile(`FILL bytes=(\d+)`)
	first := 0
	for i := 0; i < 4; i++ {
		m := fillRE.FindStringSubmatch(btrtest(c, "fill", v.Path("fill.bin")))
		n, _ := strconv.Atoi(m[1])
		// and small files, whose data is kept with the metadata
		out := c.MustPS(fmt.Sprintf(`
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
		c.Expect(c.SHA(v.Path("kept.bin")) == kept, "B6: another file changed")
	}
	c.CopyTree(v.Letter, "tree")
	verify(c, v, image.Merge(tree.Prefixed("tree"), image.Tree{"kept.bin": kept}), "B6")
}

// ---- stress ----

func stress(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b10", Size: 1 << 30})
	l := v.Letter

	// writers and snapshots (btrtest checks every file and snapshot against its model), deleted again while the
	// files are written (B8 too). No balance: one during the writes corrupts the
	// extent tree (B8), and afterwards the chunks fill the 1 GiB, so it ends in "disk full" - as on Linux (B4
	// balances).
	btrtest(c, "subvol", l+`:\ work`)
	c.MustPS(fmt.Sprintf(`New-Item -ItemType Directory %s:\snaps | Out-Null`, l), time.Minute)
	out := btrtest(c, "stress", fmt.Sprintf(`%[1]s:\work %[1]s:\snaps 150 wutrdcvfs`, l))
	if m := regexp.MustCompile(`STRESS .*`).FindString(out); m != "" {
		c.Logf("B10: %s", m)
	}
	if n, _ := scrub(c, v); n != 0 {
		c.Fatalf("B10: scrub found %d errors", n)
	}
	verify(c, v, c.GuestTree(l+`:\`), "B10")

	// several writers until the volume is full, twice: what each wrote stays. On a volume of its own: the snapshots
	// kept above can take most of the space.
	f := c.NewVolume(harness.VolumeSpec{ID: "b10f", Size: 1 << 30})
	l = f.Letter
	c.MustPS(fmt.Sprintf(`New-Item -ItemType Directory %[1]s:\full, %[1]s:\fullc | Out-Null`, l), time.Minute)
	out = btrtest(c, "fullstress", l+`:\full`)
	for _, m := range regexp.MustCompile(`FULLSTRESS round .*`).FindAllString(out, -1) {
		c.Logf("B10: %s", strings.TrimSpace(m))
	}

	// again with compression (what's written compresses to about half, so the files stay compressed)
	c.MustPS(fmt.Sprintf(`Remove-Item -Recurse -Force %s:\full`, l), 10*time.Minute)
	btrtest(c, "compress", l+`:\fullc`)
	out = btrtest(c, "fullstress", l+`:\fullc half`)
	for _, m := range regexp.MustCompile(`FULLSTRESS round .*`).FindAllString(out, -1) {
		c.Logf("B10: compressed: %s", strings.TrimSpace(m))
	}
	if n, _ := scrub(c, f); n != 0 {
		c.Fatalf("B10: scrub found %d errors", n)
	}
	verify(c, f, c.GuestTree(l+`:\`), "B10")
}

// ---- compression ----

// compression writes into free space that's all in 128 KiB pieces, without a chunk left to allocate: each part
// needs one piece, not the whole write one run (flag). By the btrfs.compression property alone, the file is
// compressed, although its first 128 KiB isn't compressible (prop). The retrieval pointers of a compressed file
// and of a fragmented one hold together.
func compression(c *harness.Ctx) {
	dumps := c.Bugchecks()
	for _, mode := range []string{"flag", "prop"} {
		v := c.NewVolume(harness.VolumeSpec{ID: "b11" + mode[:1], Size: 512 * mib})
		out := btrtest(c, "fragcomp", v.Letter+": "+mode)
		if m := regexp.MustCompile(`FRAGCOMP files=.*`).FindString(out); m != "" {
			c.Logf("B11 %s: %s", mode, strings.TrimSpace(m))
		}
		btrtest(c, "rpointers", v.Path(`packed\big.bin`))
		btrtest(c, "rpointers", v.Path(`frag\000001`))
		verify(c, v, c.GuestTree(v.Letter+`:\`), "B11 "+mode)
	}
	c.ExpectNoNewBugchecks(dumps)
}

// ---- an internal disk pulled out ----

func removal(c *harness.Ctx) {
	dumps := c.Bugchecks()
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 7300, 3*mib)}
	// a USB disk that isn't removable media: Windows takes it for a fixed disk, and QEMU pulls it out at once (an
	// NVMe disk's unplug only asks the guest, which refuses while fsx has its file open)
	v := c.NewVolume(harness.VolumeSpec{ID: "b7", Size: 400 * mib, HostFiles: files})
	want := files.Tree()
	write := func(name string) {
		c.MustPS(fmt.Sprintf(`$f = [IO.File]::Create('%s'); $b = New-Object byte[] 1000000; $f.Write($b, 0, $b.Length); $f.Flush($true); $f.Close(); Write-VolumeCache %s`, v.Path(name), v.Letter), 2*time.Minute)
		want[name] = image.BytesSHA256(make([]byte, 1000000))
	}
	pull := func(name string) {
		write(name)
		pid := c.Spawn(fmt.Sprintf("%s fsx %s 1 100000000 16777216 %s", c.Tool("fsx.exe"), v.Path("busy.bin"), c.Tool("b7_model.bin")), c.Tool("b7_fsx.txt"))
		time.Sleep(10 * time.Second)
		v.Unplug()
		time.Sleep(15 * time.Second)
		c.G.Kill(pid)
	}

	pull("flushed1.bin")
	v.HostCheck()
	v.Plug()
	v.Mount()
	got := c.GuestTree(v.Letter + `:\`)
	delete(got, "busy.bin")
	p := image.Compare(want, got, "System Volume Information", "$RECYCLE.BIN")
	c.Expect(len(p) == 0, "B7: back again, the files differ: %s", report.Head(strings.Join(p, "; "), 1500))

	pull("flushed2.bin")
	v.HostCheck()
	defer func() {
		_, err := btrfsfs.Btrfs{}.Deploy(c.VM, c.Root)
		c.Must(err, "installing WinBtrfs again")
	}()
	r := c.PS(`cmd /c "C:\opt\winbtrfs\uninstall.bat <nul 2>&1"; "RC=$LASTEXITCODE"`, 10*time.Minute)
	c.Expect(strings.Contains(r.Stdout, "RC=0"), "B7: uninstalling after the removal:\n%s", report.Tail(r.Stdout+r.Stderr, 2000))
	c.Must(c.VM.Reboot(15*time.Minute), "rebooting")
	out := c.PS(`'SERVICE=' + [bool](Get-Service btrfs -ErrorAction SilentlyContinue)`, time.Minute).Stdout
	c.Expect(strings.Contains(out, "SERVICE=False"), "B7: WinBtrfs is still there: %s", out)
	c.ExpectNoNewBugchecks(dumps)
	v.Done()
}

// ---- bugs found, and reported to WinBtrfs' author ----

func knownBugs(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b8", Size: 200 * mib})
	// a file that is cut short and grows again must read as zeros where it grew
	c.MustPS(fmt.Sprintf(`
$f = [IO.File]::Open('%s', 'Create', 'ReadWrite')
$b = New-Object byte[] 20480
for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = 0xAA }
$f.Write($b, 0, $b.Length)
$f.Flush($true)
$f.SetLength(17000)
$f.SetLength(20480)
$f.Close()`, v.Path("tail.bin")), time.Minute)
	// data written to a symlink went into the symlink: btrfs check "inline file extent too large" (WinBtrfs'
	// test reparse5; fixed in WinBtrfs: it becomes a regular file first); the host check below finds it
	btrtest(c, "symwrite", v.Path("sym5"))
	v.Remount()
	out := strings.TrimSpace(c.MustPS(fmt.Sprintf(`$b = [IO.File]::ReadAllBytes('%s'); ($b[17000..20479] | Where-Object { $_ }).Count`, v.Path("tail.bin")), time.Minute))
	c.Expect(out == "0", "B8: stale data in a file cut short and extended: %s bytes of 3480 not zero", out)
	v.Unmount()
	v.Unplug()
	v.HostCheck()
	v.Done()

	// snapshots deleted while the files are written: space leaked - the block groups counted more as used than their
	// extents took, about the data of each snapshot (btrfs check: "block group ... used ... but extent items used";
	// fixed in WinBtrfs: a shared data ref turned normal stayed in the extent's count)
	u := c.NewVolume(harness.VolumeSpec{ID: "b8s", Size: 1 << 30})
	btrtest(c, "subvol", u.Letter+`:\ work`)
	c.MustPS(fmt.Sprintf(`New-Item -ItemType Directory %s:\snaps | Out-Null`, u.Letter), time.Minute)
	out = c.PS(fmt.Sprintf(`cmd /c "%s stress %[2]s:\work %[2]s:\snaps 60 wvfs 2>&1"`, c.Tool("btrtest.exe"), u.Letter), 20*time.Minute).Stdout
	u.Unmount()
	u.Unplug()
	ok, check := u.HostCheckResult()
	c.Expect(ok, "B8: space leaked by snapshots deleted during writes (%s): %s; btrtest: %s",
		regexp.MustCompile(`super bytes used \d+ mismatches actual used \d+`).FindString(check), report.Tail(check, 1500),
		report.Head(strings.Join(strings.Fields(out), " "), 200))
	u.Done()

	// a balance while files are written, in a subvolume with snapshots: the extent tree's references went wrong
	// ("refcount 1, trying to reduce by 2") and the volume turned read-only (fixed in WinBtrfs: the relocated extent
	// item counted a shared data ref as 1, and open files were pointed at the new addresses only after the write)
	w := c.NewVolume(harness.VolumeSpec{ID: "b8b", Size: 1 << 30})
	btrtest(c, "subvol", w.Letter+`:\ work`)
	c.MustPS(fmt.Sprintf(`New-Item -ItemType Directory %s:\snaps | Out-Null`, w.Letter), time.Minute)
	out = c.PS(fmt.Sprintf(`cmd /c "%s stress %[2]s:\work %[2]s:\snaps 60 2>&1"`, c.Tool("btrtest.exe"), w.Letter), 20*time.Minute).Stdout
	c.Expect(strings.Contains(out, "STRESS_OK"), "B8: balance during writes, with snapshots: corrupts: %s", report.Head(strings.Join(strings.Fields(out), " "), 300))
	// (seen once: the corrupted volume stays "in use" and can't be closed; then it's unplugged
	// while mounted, else every later test would find WinLUKS stuck)
	if err := w.TryUnmount(); err != nil {
		c.Logf("B8: the volume that balance corrupted can't be dismounted (%s): unplugged while mounted", report.Head(strings.Join(strings.Fields(err.Error()), " "), 200))
	}
	w.Unplug()
	ok, check = w.HostCheckResult()
	c.Expect(ok, "B8: after a balance during writes, with snapshots: btrfs check: %s", report.Tail(check, 1500))
	w.Done()
}

// ---- power cuts ----

// powerCut: unlike the other file systems' F5, what a program has flushed needn't be there
// (Caps.LazyFlush): only what is older than WinBtrfs' commit interval of 30 s.
func powerCut(c *harness.Ctx) {
	tree := c.PushTree()
	v := c.NewVolume(harness.VolumeSpec{ID: "b9", Size: 4 << 30, Cached: true})
	c.CopyTree(v.Letter, "tree")
	ack, out := c.Tool("b9_ack.txt"), c.Tool("b9_out.txt")
	want := tree.Prefixed("tree")
	for i := 0; i < 3; i++ {
		dir := fmt.Sprintf("j%d", i)
		c.PS(fmt.Sprintf(`Remove-Item %s -ErrorAction SilentlyContinue; New-Item -ItemType Directory %s | Out-Null`, ack, v.Path(dir)), time.Minute)
		time.Sleep(40 * time.Second)
		pid := c.Spawn(fmt.Sprintf("%s journal %s %s %d 3600", c.Tool("fsx.exe"), v.Path(dir), ack, c.Seed+uint64(i)), out)
		time.Sleep(time.Duration(37+i*6) * time.Second)
		c.Expect(c.G.Alive(pid), "B9: fsx stopped before the power cut:\n%s", report.Tail(c.Text(out), 1500))
		res, err := c.VM.PowerCut([]*nbdcache.Server{v.Cache}, c.Seed+uint64(i), 0.5, 15*time.Minute)
		c.Must(err, "power cut")
		c.Logf("B9 power cut %d: %v", i+1, res)
		v.Rediscover()
		v.Mount()
		got := c.GuestTree(v.Path("tree"))
		p := image.Compare(tree, got)
		c.Expect(len(p) == 0, "B9: files older than the commit interval differ after power cut %d: %s", i+1, report.Head(strings.Join(p, "; "), 1500))
		c.Expect(strings.Contains(c.PS("Test-Path "+v.Path(dir), time.Minute).Stdout, "True"),
			"B9: a directory older than the commit interval is gone after power cut %d", i+1)
		c.MustPS("Remove-Item -Recurse -Force "+v.Path(dir), 5*time.Minute)
	}
	v.Unmount()
	v.Unplug()
	v.Cache.Stop()
	v.HostVerify(want, "System Volume Information", "$RECYCLE.BIN")
	v.Done()
}
