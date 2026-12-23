// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	harness.Register(harness.Test{
		ID:     "B17",
		Name:   "btrfs-send",
		OnlyFS: "btrfs",
		Run:    send,
		Title: "read-only snapshots sent as streams, whole and as changes to another one, while the volume is written to: what the " +
			"streams make, here and received by Windows on another disk, is what Linux's tools find in the snapshots; sends and " +
			"receives stopped half way leave nothing behind",
	})
}

// sendPS is what the scripts of this test have in common: $w is the subvolume, $R holds random bytes to write.
const sendPS = `
$ErrorActionPreference = 'Stop'
$l = '%[1]s'; $w = "${l}:\work"; $R = [IO.File]::ReadAllBytes("${l}:\rand.bin")
Add-Type -Namespace W -Name K -MemberDefinition '[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)] public static extern bool CreateHardLink(string n, string e, IntPtr s);'
function Tool { $o = & '%[2]s' @args | Out-String; if ($o -notmatch '_OK') { throw "btrtest ${args}: $o" } }
function Fsutil { $o = & fsutil.exe @args | Out-String; if ($LASTEXITCODE) { throw "fsutil ${args}: $o" } }
function PutData($p, $at, $n, $from) { $f = [IO.File]::Open("$w\$p", 'OpenOrCreate', 'ReadWrite'); $f.Position = $at; $f.Write($R, $from, $n); $f.Close() }
function SetSize($p, $n) { $f = [IO.File]::Open("$w\$p", 'Open', 'ReadWrite'); $f.SetLength($n); $f.Close() }
function HardLink($p, $to) { if (-not [W.K]::CreateHardLink("$w\$p", "$w\$to", 0)) { throw "link $p" } }
function SymLink($p, $to) { $o = cmd /c mklink "$w\$p" $to | Out-String; if ($LASTEXITCODE) { throw "mklink ${p}: $o" } }
function MoveTo($p, $to) { if ([IO.Directory]::Exists("$w\$p")) { [IO.Directory]::Move("$w\$p", "$w\$to") } else { [IO.File]::Move("$w\$p", "$w\$to") } }
function DeleteAll($p) { if ([IO.Directory]::Exists("$w\$p")) { [IO.Directory]::Delete("$w\$p", $true) } else { [IO.File]::Delete("$w\$p") } }
function NewFolder($p) { [void][IO.Directory]::CreateDirectory("$w\$p") }
function SetHidden($p, $on) { [IO.File]::SetAttributes("$w\$p", $(if ($on) { 'Hidden' } else { 'Normal' })) }
function CloneTo($p, $to) { Tool reflink "$w\$p" "$w\$to" }
function SetStream($p, $s, $v) { Tool stream "$w\$p" $s $v }
function DropStream($p, $s) { Tool stream "$w\$p" $s }
`

// changes makes random changes to the files below one directory of the subvolume. There are few names, so what was
// there before, and what had been deleted, is replaced all the time, by files and by directories.
type changes struct {
	rng    *pattern.Rng
	files  []string
	dirs   []string // the first is the one all is in
	script []string
}

const randBytes = 1 << 20

func (c *changes) below(n int) int { return int(c.rng.Next() % uint64(n)) }

func (c *changes) do(format string, args ...any) {
	c.script = append(c.script, fmt.Sprintf(format, args...))
}

func (c *changes) taken(p string) bool {
	return slices.Contains(c.files, p) || slices.Contains(c.dirs, p)
}

// newName finds a name that isn't taken (or, for a move, isn't below what is moved).
func (c *changes) newName(moving string) string {
	names := []string{"a", "b", "c", "d", "e", "f", "a longer name", "ünicöde"}
	for {
		p := c.dirs[c.below(len(c.dirs))] + `\` + names[c.below(len(names))]
		if !c.taken(p) && !strings.HasPrefix(p+`\`, moving+`\`) && strings.Count(p, `\`) < 8 {
			return p
		}
		if c.below(40) == 0 {
			return c.dirs[0] + fmt.Sprintf(`\n%d`, c.rng.Next()%1e9)
		}
	}
}

// gone forgets p and what is below it, or moves it.
func (c *changes) gone(p, to string) {
	edit := func(l []string) (out []string) {
		for _, x := range l {
			if x != p && !strings.HasPrefix(x, p+`\`) {
				out = append(out, x)
			} else if to != "" {
				out = append(out, to+x[len(p):])
			}
		}
		return
	}
	c.files, c.dirs = edit(c.files), edit(c.dirs)
}

func (c *changes) make(n int) string {
	c.script = nil
	for range n {
		op := c.below(100)
		if len(c.files) < 5 || op < 20 {
			p := c.newName("-")
			c.do(`PutData '%s' 0 %d %d`, p, []int{0, 700, 5000, 70000}[c.below(4)], c.below(randBytes/2))
			c.files = append(c.files, p)
			continue
		}
		f := c.files[c.below(len(c.files))]
		switch {
		case op < 27:
			p := c.newName("-")
			c.do(`NewFolder '%s'`, p)
			c.dirs = append(c.dirs, p)
		case op < 40:
			c.do(`PutData '%s' %d %d %d`, f, c.below(200000), 1+c.below(20000), c.below(randBytes/2))
		case op < 46:
			c.do(`SetSize '%s' %d`, f, c.below(100000))
		case op < 58:
			p := c.newName(f)
			c.do(`MoveTo '%s' '%s'`, f, p)
			c.gone(f, p)
		case op < 70 && len(c.dirs) > 1:
			d := c.dirs[1+c.below(len(c.dirs)-1)]
			p := c.newName(d)
			c.do(`MoveTo '%s' '%s'`, d, p)
			c.gone(d, p)
		case op < 78:
			c.do(`DeleteAll '%s'`, f)
			c.gone(f, "")
		case op < 81 && len(c.dirs) > 1:
			d := c.dirs[1+c.below(len(c.dirs)-1)]
			c.do(`DeleteAll '%s'`, d)
			c.gone(d, "")
		case op < 88:
			p := c.newName("-")
			c.do(`HardLink '%s' '%s'`, p, f)
			c.files = append(c.files, p)
		case op < 92:
			p := c.newName("-")
			c.do(`CloneTo '%s' '%s'`, f, p)
			c.files = append(c.files, p)
		case op < 96:
			c.do(`SetHidden '%s' $%t`, f, c.below(2) == 0)
		default:
			c.do(`SetStream '%s' 's' '%d'`, f, c.rng.Next())
		}
	}
	return strings.Join(c.script, "\n")
}

func send(c *harness.Ctx) {
	text := bytes.Repeat([]byte("the same line again and again, which compresses well\n"), 6000)
	c.FS = btrfsfs.With("--compress", "zstd", "--subvol", "rw:work")
	v := c.NewVolume(harness.VolumeSpec{ID: "b17", Size: 1 << 30, HostFiles: image.Files{
		"rand.bin":              pattern.Bytes(c.Seed, 7900, randBytes),
		"other/file":            []byte("outside"),
		"work/linux/text.txt":   text,
		"work/linux/small.txt":  text[:3000], // (compressed, inside the tree)
		"work/linux/large.bin":  pattern.Bytes(c.Seed, 7901, 3*mib+17),
		"work/deep/a/b/c.txt":   []byte("deep"),
		"work/one/file":         []byte("in one"),
		"work/two/file":         []byte("in two"),
		"work/gone/x/y/z.txt":   []byte("z"),
		"work/gone/a.txt":       []byte("a"),
		"work/replaced/old.txt": []byte("old"),
		"work/moved/in/it.txt":  text[:10000],
	}})
	l := v.Letter
	rnd := &changes{rng: pattern.NewRng(c.Seed, 7902), dirs: []string{"rnd"}}
	do := func(script string) {
		c.MustPS(fmt.Sprintf(sendPS, l, c.Tool("btrtest.exe"))+script, 20*time.Minute)
	}
	snapshot := func(name string) { btrtest(c, "snapshot", fmt.Sprintf(`%[1]s:\work %[1]s:\ %[2]s ro`, l, name)) }

	do(`
NewFolder 'rnd'; NewFolder 'empty'
PutData 'big.bin' 0 1000000 0; PutData 'big.bin' 1000000 900001 50000
PutData 'holes.bin' 0 5000 100; Fsutil sparse setflag "$w\holes.bin"; PutData 'holes.bin' 1500000 70001 7
CloneTo 'big.bin' 'clone.bin'; PutData 'clone.bin' 300000 5000 9
HardLink 'one\link' 'linux\large.bin'; HardLink 'link2' 'linux\large.bin'
SymLink 'sym' 'linux\text.txt'; SymLink 'dangling' 'no\such\file'
SetStream 'big.bin' 'first' 'a stream'; SetStream 'one' 'ondir' 'a stream of a directory'
Tool mknod $w fifo p; Tool mknod $w sock s; Tool mknod $w chr c 5 1; Tool mknod $w blk b 259 70000
Tool inode "$w\linux\small.txt" 2755 1000 1001; Tool inode "$w\one" 750 1000 1001
` + rnd.make(200))
	snapshot("s1")
	do(`
PutData 'big.bin' 500000 100000 12345; SetSize 'clone.bin' 600001; Fsutil file setzerodata offset=200704 length=300000 "$w\big.bin"
PutData 'holes.bin' 700000 10 5; CloneTo 'linux\large.bin' 'linux\copy.bin'
MoveTo 'one' 'three'; MoveTo 'two' 'one'; MoveTo 'three' 'two'
MoveTo 'moved' 'empty\moved'; MoveTo 'empty\moved\in' 'in'; MoveTo 'empty' 'moved'
DeleteAll 'gone'; PutData 'gone' 0 100 3
DeleteAll 'replaced'; NewFolder 'replaced'; PutData 'replaced\old.txt' 0 5000 77
DeleteAll 'link2'; HardLink 'link3' 'two\link'; DeleteAll 'two\link'
DeleteAll 'sym'; SymLink 'sym' 'linux'; DeleteAll 'fifo'; Tool mknod $w fifo c 1 3
SetStream 'big.bin' 'first' 'changed'; DropStream 'two' 'ondir'; SetStream 'linux\text.txt' 'new' 'x'
Tool inode "$w\linux\small.txt" 2755 1002 1001; Tool inode "$w\deep" 700 0 5
` + rnd.make(200))
	snapshot("s2")
	do(`PutData 'deep\a\b\c.txt' 4 10 0`) // (nothing else, not even the root directory)
	snapshot("s3")
	do(`
MoveTo 'deep\a\b' 'b'; DeleteAll 'deep'; MoveTo 'b' 'deep'; MoveTo 'linux' 'deep\linux'
MoveTo 'in\it.txt' 'moved\it.txt'; DeleteAll 'in'; SetSize 'big.bin' 0; PutData 'clone.bin' 600001 200000 4
` + rnd.make(200))
	snapshot("s4")
	// the same once more, to be sent in other ways: names and subvolumes are received once each
	for name, of := range map[string]string{"s1b": "s1", "s3b": "s3", "s4b": "s4", "s4c": "s4"} {
		btrtest(c, "snapshot", fmt.Sprintf(`%[1]s:\%[3]s %[1]s:\ %[2]s ro`, l, name, of))
	}

	// stopped sends first: that snapshot is deleted afterwards
	btrtest(c, "snapshot", fmt.Sprintf(`%[1]s:\work %[1]s:\ spare ro`, l))
	c.Logf("B17: %s", strings.TrimSpace(btrtest(c, "sendcancel", l+`:\spare 60`)))
	c.Logf("B17: %s", strings.TrimSpace(btrtest(c, "senddismount", fmt.Sprintf(`%[1]s %[1]s:\s1`, l))))
	c.MustPS(fmt.Sprintf(`for ($i = 0; $i -lt 30 -and -not (Test-Path %[1]s:\); $i++) { Start-Sleep 1 }`, l), 2*time.Minute)
	c.MustPS(fmt.Sprintf(`[IO.Directory]::Delete('%[1]s:\spare', $true); [void](mkdir %[1]s:\streams, %[1]s:\churn)`, l), 5*time.Minute)

	streams := []struct{ of, from string }{ // from: the parent, and the subvolumes to clone from
		{"s1", ""}, {"s2", "s1"}, {"s3", "s2"}, {"s4", "s3"}, {"s4b", ""}, {"s4c", "s1 s2 s3"}, {"s1b", "s4"}, {"s3b", "- s1"}}
	for i, s := range streams {
		args := fmt.Sprintf(`%[1]s:\streams\%[2]d %[1]s:\churn %[1]s:\%[3]s`, l, i, s.of)
		for _, f := range strings.Fields(s.from) {
			if f != "-" {
				f = l + `:\` + f
			}
			args += " " + f
		}
		c.Logf("B17: %s from %q: %s", s.of, s.from, strings.Fields(btrtest(c, "send", args))[1:3])
	}

	read := func(v *harness.Volume, names []string) (string, map[string]*btrfsfs.Subvolume) {
		v.Unmount()
		v.Unplug()
		img := v.PlainImage()
		defer os.Remove(img)
		c.HostCheckFS(img, v.Spec.ID)
		restored, err := btrfsfs.Restore(img, c.Work)
		c.Must(err, "restoring the files of %s", v.Spec.ID)
		c.Defer(func() { os.RemoveAll(restored) })
		subs, err := btrfsfs.ReadSubvolumes(img, restored, names...)
		c.Must(err, "reading the snapshots of %s", v.Spec.ID)
		return restored, subs
	}
	var names []string
	for _, s := range streams {
		names = append(names, s.of)
	}
	restored, want := read(v, names)
	// the comparison would be empty if this weren't there
	for name, there := range map[string]bool{"big.bin": true, "sym": true, "blk": true, "gone/x/y/z.txt": true, "no": false} {
		c.Expect((want["s1"].Find(name) != nil) == there, "B17: the snapshot s1 as Linux's tools read it: %s", name)
	}
	var rcv btrfsfs.Receiver
	var bad []string
	files := image.Files{"other": []byte("there before")}
	for i, s := range streams {
		p := filepath.Join(restored, "streams", fmt.Sprint(i))
		what := fmt.Sprintf("stream %d, %s from %q", i, s.of, s.from)
		b, err := os.ReadFile(p)
		c.Must(err, "%s", what)
		files[fmt.Sprintf("streams/%d", i)] = b
		got, n, err := rcv.Receive(b)
		if err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", what, err))
			continue
		}
		c.Logf("B17: %s: %d bytes, %v", what, len(b), n)
		linux, err := btrfsfs.DumpStream(p)
		if err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", what, err))
		}
		for k, x := range n {
			if err == nil && k != "end" && linux[k] != x {
				bad = append(bad, fmt.Sprintf("%s: btrfs receive sees %d commands %s of %d", what, linux[k], k, x))
			}
		}
		if got.Name != s.of || got.UUID != want[s.of].UUID || got.CTransID != want[s.of].CTransID {
			bad = append(bad, fmt.Sprintf("%s: it says it's %s %s/%d, should be %s/%d", what, got.Name, got.UUID, got.CTransID, want[s.of].UUID, want[s.of].CTransID))
		}
		if d := want[s.of].Compare(got); len(d) > 0 {
			bad = append(bad, fmt.Sprintf("%s: %d differences: %s", what, len(d), report.Head(strings.Join(d, "; "), 1500)))
		}
	}
	os.RemoveAll(restored)
	c.Expect(len(bad) == 0, "B17: %s", strings.Join(bad, "\n"))
	v.Done()

	// Windows receives them on another disk; first one that's cut short, which leaves nothing behind
	whole := files["streams/4"]
	files["streams/cut"] = whole[:len(whole)*6/10]
	c.FS = btrfsfs.Btrfs{}
	t := c.NewVolume(harness.VolumeSpec{ID: "b17r", Size: 1 << 30, HostFiles: files})
	receive := func(file string) string {
		return strings.TrimSpace(c.MustPS(fmt.Sprintf(`
$e = "$env:TEMP\b17.txt"
Start-Process rundll32.exe -ArgumentList 'shellbtrfs.dll,RecvSubvol %[1]s:\streams\%[2]s %[1]s:\' -Wait -RedirectStandardError $e
Get-Content $e -Raw; Remove-Item $e`, t.Letter, file), 20*time.Minute))
	}
	out := receive("cut")
	left := strings.TrimSpace(c.MustPS(fmt.Sprintf(`@(Get-ChildItem %s:\ -Force -Name | Where-Object { $_ -notmatch 'System Volume|RECYCLE' } | Sort-Object) -join ' '`, t.Letter), time.Minute))
	c.Expect(out != "" && left == "other streams", "B17: receiving a stream that was cut short said %q and left %q", out, left)
	for i, s := range streams {
		if out := receive(fmt.Sprint(i)); out != "" {
			bad = append(bad, fmt.Sprintf("Windows receiving stream %d, %s from %q: %s", i, s.of, s.from, out))
			names = names[:i]
			break
		}
	}

	_, received := read(t, names)
	for _, n := range names {
		var d []string
		for _, p := range want[n].Compare(received[n]) {
			// (what Linux made has no ACL; made in Windows, it gets one)
			if !strings.HasSuffix(p, `unexpected xattr "security.NTACL"`) {
				d = append(d, p)
			}
		}
		if received[n].UUID != want[n].UUID {
			d = append(d, "it isn't marked as received")
		}
		if len(d) > 0 {
			bad = append(bad, fmt.Sprintf("%s as received by Windows: %d differences: %s", n, len(d), report.Head(strings.Join(d, "; "), 1500)))
		}
	}
	c.Expect(len(bad) == 0, "B17: %s", strings.Join(bad, "\n"))
	t.Done()
}
