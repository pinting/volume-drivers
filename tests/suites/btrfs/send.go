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

func (c *changes) below(n int) int {
	return int(c.rng.Next() % uint64(n))
}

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

// sentStream is a snapshot that is sent; from are the parent ("-": none) and the subvolumes to clone from.
type sentStream struct{ of, from string }

var sentStreams = []sentStream{
	{"s1", ""}, {"s2", "s1"}, {"s3", "s2"}, {"s4", "s3"}, {"s4b", ""}, {"s4c", "s1 s2 s3"}, {"s1b", "s4"}, {"s3b", "- s1"}}

// sendTest is the volume whose subvolume "work" is changed, snapshotted and sent.
type sendTest struct {
	c    *harness.Ctx
	v    *harness.Volume
	rnd  *changes
	want map[string]*btrfsfs.Subvolume // the snapshots, as Linux's tools find them
}

func send(c *harness.Ctx) {
	s := newSendTest(c)

	s.makeSnapshots()
	s.stoppedSends()

	files := s.checkStreams(s.sendAll())

	s.v.Done()
	s.receivedByWindows(files)
}

func newSendTest(c *harness.Ctx) *sendTest {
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

	return &sendTest{c: c, v: v, rnd: &changes{rng: pattern.NewRng(c.Seed, 7902), dirs: []string{"rnd"}}}
}

func (s *sendTest) do(script string) {
	s.c.MustRunPS(fmt.Sprintf(sendPS, s.v.Letter, s.c.Tool("btrtest.exe"))+script, 20*time.Minute)
}

// snapshotOf makes a read-only snapshot of a subvolume.
func (s *sendTest) snapshotOf(of, name string) {
	btrtest(s.c, "snapshot", fmt.Sprintf(`%[1]s:\%[2]s %[1]s:\ %[3]s ro`, s.v.Letter, of, name))
}

func (s *sendTest) snapshot(name string) {
	s.snapshotOf("work", name)
}

// makeSnapshots changes the subvolume in every way, and makes a snapshot after each step.
func (s *sendTest) makeSnapshots() {
	s.do(`
NewFolder 'rnd'; NewFolder 'empty'
PutData 'big.bin' 0 1000000 0; PutData 'big.bin' 1000000 900001 50000
PutData 'holes.bin' 0 5000 100; Fsutil sparse setflag "$w\holes.bin"; PutData 'holes.bin' 1500000 70001 7
CloneTo 'big.bin' 'clone.bin'; PutData 'clone.bin' 300000 5000 9
HardLink 'one\link' 'linux\large.bin'; HardLink 'link2' 'linux\large.bin'
SymLink 'sym' 'linux\text.txt'; SymLink 'dangling' 'no\such\file'
SetStream 'big.bin' 'first' 'a stream'; SetStream 'one' 'ondir' 'a stream of a directory'
Tool mknod $w fifo p; Tool mknod $w sock s; Tool mknod $w chr c 5 1; Tool mknod $w blk b 259 70000
Tool inode "$w\linux\small.txt" 2755 1000 1001; Tool inode "$w\one" 750 1000 1001
` + s.rnd.make(200))

	s.snapshot("s1")
	s.do(`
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
` + s.rnd.make(200))

	s.snapshot("s2")
	s.do(`PutData 'deep\a\b\c.txt' 4 10 0`) // (nothing else, not even the root directory)
	s.snapshot("s3")
	s.do(`
MoveTo 'deep\a\b' 'b'; DeleteAll 'deep'; MoveTo 'b' 'deep'; MoveTo 'linux' 'deep\linux'
MoveTo 'in\it.txt' 'moved\it.txt'; DeleteAll 'in'; SetSize 'big.bin' 0; PutData 'clone.bin' 600001 200000 4
` + s.rnd.make(200))

	s.snapshot("s4")

	// the same once more, to be sent in other ways: names and subvolumes are received once each
	for _, again := range [][2]string{{"s1", "s1b"}, {"s3", "s3b"}, {"s4", "s4b"}, {"s4", "s4c"}} {
		s.snapshotOf(again[0], again[1])
	}
}

// stoppedSends sends a snapshot that is deleted afterwards, and stops half way, and dismounts the volume under a send.
func (s *sendTest) stoppedSends() {
	c, l := s.c, s.v.Letter

	s.snapshot("spare")
	c.Logf("B17: %s", btrtest(c, "sendcancel", l+`:\spare 60`))
	c.Logf("B17: %s", btrtest(c, "senddismount", fmt.Sprintf(`%[1]s %[1]s:\s1`, l)))
	awaitVolume(c, l)
	c.MustRunPS(fmt.Sprintf(`[IO.Directory]::Delete('%[1]s:\spare', $true); [void](mkdir %[1]s:\streams, %[1]s:\churn)`, l), 5*time.Minute)
}

// sendAll sends the streams into files on the volume, which is written to meanwhile.
func (s *sendTest) sendAll() (names []string) {
	l := s.v.Letter

	for i, x := range sentStreams {
		args := fmt.Sprintf(`%[1]s:\streams\%[2]d %[1]s:\churn %[1]s:\%[3]s`, l, i, x.of)

		for _, f := range strings.Fields(x.from) {
			if f != "-" {
				f = l + `:\` + f
			}

			args += " " + f
		}

		s.c.Logf("B17: %s from %q: %s", x.of, x.from, strings.Fields(btrtest(s.c, "send", args))[1:3])

		names = append(names, x.of)
	}

	return
}

// readSnapshots ejects a volume and reads its snapshots, and restores its files into a folder of the host.
func readSnapshots(c *harness.Ctx, v *harness.Volume, names []string) (string, map[string]*btrfsfs.Subvolume) {
	v.Eject()

	img := v.ExtractImage()

	defer os.Remove(img)

	c.HostCheckFS(img, v.Spec.ID)

	restored, err := btrfsfs.Restore(img, c.Work)

	c.Must(err, "restoring the files of %s", v.Spec.ID)
	c.Defer(func() { os.RemoveAll(restored) })

	subs, err := btrfsfs.ReadSubvolumes(img, restored, names...)

	c.Must(err, "reading the snapshots of %s", v.Spec.ID)

	return restored, subs
}

// checkStreams receives the streams here, and compares what they make with the snapshots. It returns the files for the
// disk that Windows is to receive them on.
func (s *sendTest) checkStreams(names []string) image.Files {
	c := s.c
	var restored string
	restored, s.want = readSnapshots(c, s.v, names)

	defer os.RemoveAll(restored)

	// the comparison would be empty if this weren't there
	for name, there := range map[string]bool{"big.bin": true, "sym": true, "blk": true, "gone/x/y/z.txt": true, "no": false} {
		c.Expect((s.want["s1"].Find(name) != nil) == there, "B17: the snapshot s1 as Linux's tools read it: %s", name)
	}

	var rcv btrfsfs.Receiver
	var bad []string
	files := image.Files{"other": []byte("there before")}

	for i, x := range sentStreams {
		p := filepath.Join(restored, "streams", fmt.Sprint(i))
		what := fmt.Sprintf("stream %d, %s from %q", i, x.of, x.from)
		b, err := os.ReadFile(p)

		c.Must(err, "%s", what)

		files[fmt.Sprintf("streams/%d", i)] = b

		for _, problem := range s.checkStream(&rcv, x.of, p, b, what) {
			bad = append(bad, what+": "+problem)
		}
	}

	c.Expect(len(bad) == 0, "B17: %s", strings.Join(bad, "\n"))

	return files
}

// checkStream receives one stream, which is in a file, and compares it with the snapshot it was made of.
func (s *sendTest) checkStream(rcv *btrfsfs.Receiver, of, path string, stream []byte, what string) (bad []string) {
	got, n, err := rcv.Receive(stream)

	if err != nil {
		return []string{err.Error()}
	}

	s.c.Logf("B17: %s: %d bytes, %v", what, len(stream), n)

	linux, err := btrfsfs.DumpStream(path)

	if err != nil {
		bad = append(bad, err.Error())
	}

	for k, x := range n {
		if err == nil && k != "end" && linux[k] != x {
			bad = append(bad, fmt.Sprintf("btrfs receive sees %d commands %s of %d", linux[k], k, x))
		}
	}

	want := s.want[of]

	if got.Name != of || got.UUID != want.UUID || got.CTransID != want.CTransID {
		bad = append(bad, fmt.Sprintf("it says it's %s %s/%d, should be %s/%d", got.Name, got.UUID, got.CTransID, want.UUID, want.CTransID))
	}

	if d := want.Compare(got); len(d) > 0 {
		bad = append(bad, fmt.Sprintf("%d differences: %s", len(d), report.Head(strings.Join(d, "; "), 1500)))
	}

	return
}

// receivedByWindows receives the streams on another disk; first one that's cut short, which leaves nothing behind.
func (s *sendTest) receivedByWindows(files image.Files) {
	c := s.c
	whole := files["streams/4"]
	files["streams/cut"] = whole[:len(whole)*6/10]
	c.FS = btrfsfs.Btrfs{}
	t := c.NewVolume(harness.VolumeSpec{ID: "b17r", Size: 1 << 30, HostFiles: files})
	receive := func(file string) string {
		return strings.TrimSpace(c.MustRunPS(fmt.Sprintf(`
$e = "$env:TEMP\b17.txt"
Start-Process rundll32.exe -ArgumentList 'shellbtrfs.dll,RecvSubvol %[1]s:\streams\%[2]s %[1]s:\' -Wait -RedirectStandardError $e
Get-Content $e -Raw; Remove-Item $e`, t.Letter, file), 20*time.Minute))
	}

	out := receive("cut")
	left := strings.TrimSpace(c.MustRunPS(fmt.Sprintf(`@(Get-ChildItem %s:\ -Force -Name | Where-Object { $_ -notmatch 'System Volume|RECYCLE' } | Sort-Object) -join ' '`, t.Letter), time.Minute))

	c.Expect(out != "" && left == "other streams", "B17: receiving a stream that was cut short said %q and left %q", out, left)

	var bad, names []string

	for i, x := range sentStreams {
		if out := receive(fmt.Sprint(i)); out != "" {
			bad = append(bad, fmt.Sprintf("Windows receiving stream %d, %s from %q: %s", i, x.of, x.from, out))

			break
		}

		names = append(names, x.of)
	}

	_, received := readSnapshots(c, t, names)

	for _, n := range names {
		// (what Linux made has no ACL; made in Windows, it gets one)
		d := slices.DeleteFunc(s.want[n].Compare(received[n]), func(p string) bool {
			return strings.HasSuffix(p, `unexpected xattr "security.NTACL"`)
		})

		if received[n].UUID != s.want[n].UUID {
			d = append(d, "it isn't marked as received")
		}

		if len(d) > 0 {
			bad = append(bad, fmt.Sprintf("%s as received by Windows: %d differences: %s", n, len(d), report.Head(strings.Join(d, "; "), 1500)))
		}
	}

	c.Expect(len(bad) == 0, "B17: %s", strings.Join(bad, "\n"))
	t.Done()
}
