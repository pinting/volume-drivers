// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	_ "embed"
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:   "B17",
		Name: "btrfs-send",
		Run:  testSend,
		Title: "read-only snapshots sent as streams, whole and as changes to another one, while the volume is written to: what the " +
			"streams make, here and received by Windows on another disk, is what Linux's tools find in the snapshots; sends and " +
			"receives stopped half way leave nothing behind",
	})
}

//go:embed send.ps1
var sendScript string

// sentStream is a snapshot to be sent. from contains the parent ("-" for none) and the subvolumes
// to clone from.
type sentStream struct {
	of   string
	from string
}

var sentStreams = []sentStream{
	{of: "s1"},
	{of: "s2", from: "s1"},
	{of: "s3", from: "s2"},
	{of: "s4", from: "s3"},
	{of: "s4b"},
	{of: "s4c", from: "s1 s2 s3"},
	{of: "s1b", from: "s4"},
	{of: "s3b", from: "- s1"},
}

// sendTest is a volume with a subvolume "work" that gets changed, snapshotted and sent.
type sendTest struct {
	c      *harness.Ctx
	v      *harness.Volume
	random *treeChanges
	want   map[string]*btrfsfs.Subvolume // snapshots as read by Linux's tools
}

func testSend(c *harness.Ctx) {
	s := newSendTest(c)

	s.makeSnapshots()
	s.checkStoppedSends()
	s.sendAll()

	files := s.checkStreams()

	s.v.Done()
	s.checkReceivedByWindows(files)
}

func newSendTest(c *harness.Ctx) *sendTest {
	text := bytes.Repeat([]byte("the same line again and again, which compresses well\n"), 6000)
	c.FS = btrfsfs.New("--compress", "zstd", "--subvol", "rw:work")
	v := c.NewVolume(harness.VolumeSpec{ID: "b17", Size: 1 << 30, HostFiles: image.Files{
		"rand.bin":              pattern.Bytes(c.Seed, 7900, randomBytes),
		"other/file":            []byte("outside"),
		"work/linux/text.txt":   text,
		"work/linux/small.txt":  text[:3000], // compressed and stored inline
		"work/linux/large.bin":  pattern.Bytes(c.Seed, 7901, 3*mib+17),
		"work/deep/a/b/c.txt":   []byte("deep"),
		"work/one/file":         []byte("in one"),
		"work/two/file":         []byte("in two"),
		"work/gone/x/y/z.txt":   []byte("z"),
		"work/gone/a.txt":       []byte("a"),
		"work/replaced/old.txt": []byte("old"),
		"work/moved/in/it.txt":  text[:10000],
	}})

	return &sendTest{
		c:      c,
		v:      v,
		random: &treeChanges{rng: pattern.NewRng(c.Seed, 7902), dirs: []string{"rnd"}},
	}
}

func (s *sendTest) runScript(script string) {
	s.c.MustRunPS(renderPS(sendScript, s.v.Letter, "tool", s.c.Tool("btrtest.exe"))+script, 20*time.Minute)
}

// snapshot creates a read-only snapshot of a subvolume.
func (s *sendTest) snapshot(of, name string) {
	runTool(s.c, "snapshot", fmt.Sprintf(`%s %s:\ %s ro`, s.v.Path(of), s.v.Letter, name))
}

// these functions are in send.ps1
const firstChanges = `
NewFolder 'rnd'
NewFolder 'empty'
PutData 'big.bin' 0 1000000 0
PutData 'big.bin' 1000000 900001 50000
PutData 'holes.bin' 0 5000 100
Fsutil sparse setflag "$w\holes.bin"
PutData 'holes.bin' 1500000 70001 7
CloneTo 'big.bin' 'clone.bin'
PutData 'clone.bin' 300000 5000 9
HardLink 'one\link' 'linux\large.bin'
HardLink 'link2' 'linux\large.bin'
SymLink 'sym' 'linux\text.txt'
SymLink 'dangling' 'no\such\file'
SetStream 'big.bin' 'first' 'a stream'
SetStream 'one' 'ondir' 'a stream of a directory'
Tool mknod $w fifo p
Tool mknod $w sock s
Tool mknod $w chr c 5 1
Tool mknod $w blk b 259 70000
Tool inode "$w\linux\small.txt" 2755 1000 1001
Tool inode "$w\one" 750 1000 1001
`

const secondChanges = `
PutData 'big.bin' 500000 100000 12345
SetSize 'clone.bin' 600001
Fsutil file setzerodata offset=200704 length=300000 "$w\big.bin"
PutData 'holes.bin' 700000 10 5
CloneTo 'linux\large.bin' 'linux\copy.bin'
MoveTo 'one' 'three'
MoveTo 'two' 'one'
MoveTo 'three' 'two'
MoveTo 'moved' 'empty\moved'
MoveTo 'empty\moved\in' 'in'
MoveTo 'empty' 'moved'
DeleteAll 'gone'
PutData 'gone' 0 100 3
DeleteAll 'replaced'
NewFolder 'replaced'
PutData 'replaced\old.txt' 0 5000 77
DeleteAll 'link2'
HardLink 'link3' 'two\link'
DeleteAll 'two\link'
DeleteAll 'sym'
SymLink 'sym' 'linux'
DeleteAll 'fifo'
Tool mknod $w fifo c 1 3
SetStream 'big.bin' 'first' 'changed'
DropStream 'two' 'ondir'
SetStream 'linux\text.txt' 'new' 'x'
Tool inode "$w\linux\small.txt" 2755 1002 1001
Tool inode "$w\deep" 700 0 5
`

const lastChanges = `
MoveTo 'deep\a\b' 'b'
DeleteAll 'deep'
MoveTo 'b' 'deep'
MoveTo 'linux' 'deep\linux'
MoveTo 'in\it.txt' 'moved\it.txt'
DeleteAll 'in'
SetSize 'big.bin' 0
PutData 'clone.bin' 600001 200000 4
`

// makeSnapshots makes all sorts of changes to the subvolume, and creates a snapshot after each
// step.
func (s *sendTest) makeSnapshots() {
	s.runScript(firstChanges + s.random.generate(200))
	s.snapshot("work", "s1")
	s.runScript(secondChanges + s.random.generate(200))
	s.snapshot("work", "s2")
	s.runScript(`PutData 'deep\a\b\c.txt' 4 10 0`) // don't change anything else, not even the root directory
	s.snapshot("work", "s3")
	s.runScript(lastChanges + s.random.generate(200))
	s.snapshot("work", "s4")

	// Create another one for sending in different ways, as each name and subvolume only gets received
	// once.
	s.snapshot("s1", "s1b")
	s.snapshot("s3", "s3b")
	s.snapshot("s4", "s4b")
	s.snapshot("s4", "s4c")
}

// checkStoppedSends sends a snapshot that's deleted afterwards while the computer is busy, stops
// sending halfway, and dismounts the volume while it's sending.
func (s *sendTest) checkStoppedSends() {
	s.snapshot("work", "spare")
	s.c.Logf("B17: %s", runTool(s.c, "sendbusy", s.v.Path("spare")))
	s.c.Logf("B17: %s", runTool(s.c, "sendcancel", s.v.Path("spare")+" 60"))
	s.c.Logf("B17: %s", runTool(s.c, "senddismount", s.v.Letter+" "+s.v.Path("s1")))
	waitVolume(s.c, s.v.Letter)
	s.c.MustRunPS(renderPS(`[IO.Directory]::Delete('{{l}}:\spare', $true)
[void](mkdir {{l}}:\streams, {{l}}:\churn)`, s.v.Letter), 5*time.Minute)
}

// sendAll sends the streams to files on the volume while it's being written to.
func (s *sendTest) sendAll() {
	for i, stream := range sentStreams {
		args := []string{s.v.Path(fmt.Sprintf(`streams\%d`, i)), s.v.Path("churn"), s.v.Path(stream.of)}

		for _, from := range strings.Fields(stream.from) {
			if from != "-" {
				from = s.v.Path(from)
			}

			args = append(args, from)
		}

		out := runTool(s.c, "send", strings.Join(args, " "))

		s.c.Logf("B17: %s from %q: %s", stream.of, stream.from, strings.Fields(out)[1:3])
	}
}
