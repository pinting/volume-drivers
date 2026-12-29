// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

// readSnapshots ejects a volume, reads its snapshots, and extracts its files to a directory on the
// host.
func readSnapshots(c *harness.Ctx, v *harness.Volume, names []string) (string, map[string]*btrfsfs.Subvolume) {
	v.Eject()

	img := v.ExtractImage()

	defer os.Remove(img)

	c.HostCheckFS(img, v.Spec.ID)

	restored, err := btrfsfs.Restore(img, c.Work)

	c.Must(err, "restoring the files of %s", v.Spec.ID)
	c.Defer(func() { os.RemoveAll(restored) })

	snapshots, err := btrfsfs.ReadSubvolumes(img, restored, names...)

	c.Must(err, "reading the snapshots of %s", v.Spec.ID)

	return restored, snapshots
}

// checkStreams receives the streams on the host and compares the results with the snapshots. It
// returns the files for the disk on which Windows is going to receive them.
func (s *sendTest) checkStreams() image.Files {
	var names []string

	for _, stream := range sentStreams {
		names = append(names, stream.of)
	}

	restored, snapshots := readSnapshots(s.c, s.v, names)

	defer os.RemoveAll(restored)

	s.want = snapshots

	s.checkSnapshotRead()

	var (
		receiver btrfsfs.Receiver
		problems []string
	)

	files := image.Files{"other": []byte("there before")}

	for i, stream := range sentStreams {
		what := fmt.Sprintf("stream %d, %s from %q", i, stream.of, stream.from)
		path := filepath.Join(restored, "streams", strconv.Itoa(i))
		content, err := os.ReadFile(path)

		s.c.Must(err, "%s", what)

		files[fmt.Sprintf("streams/%d", i)] = content

		for _, problem := range s.checkStream(&receiver, stream.of, path, content) {
			problems = append(problems, what+": "+problem)
		}
	}

	s.c.Expect(len(problems) == 0, "B17: %s", strings.Join(problems, "\n"))

	return files
}

// checkSnapshotRead checks that Linux's tools have found these, as otherwise we would be comparing
// nothing.
func (s *sendTest) checkSnapshotRead() {
	for name, there := range map[string]bool{
		"big.bin":        true,
		"sym":            true,
		"blk":            true,
		"gone/x/y/z.txt": true,
		"no":             false,
	} {
		s.c.Expect((s.want["s1"].Find(name) != nil) == there, "B17: the snapshot s1 as Linux's tools read it: %s", name)
	}
}

// checkStream receives a stream from a file, compares the result with the original snapshot, and
// returns the problems.
func (s *sendTest) checkStream(receiver *btrfsfs.Receiver, of, path string, stream []byte) []string {
	got, commands, err := receiver.Receive(stream)

	if err != nil {
		return []string{err.Error()}
	}

	s.c.Logf("B17: %s: %d bytes, %v", of, len(stream), commands)

	linux, err := btrfsfs.DumpStream(path)

	if err != nil {
		return []string{err.Error()}
	}

	var problems []string

	for command, count := range commands {
		if command != "end" && linux[command] != count {
			problems = append(problems, fmt.Sprintf("btrfs receive sees %d commands %s of %d", linux[command], command, count))
		}
	}

	want := s.want[of]

	if got.Name != of || got.UUID != want.UUID || got.CTransID != want.CTransID {
		problems = append(problems, fmt.Sprintf("it says it's %s %s/%d, should be %s/%d",
			got.Name, got.UUID, got.CTransID, want.UUID, want.CTransID))
	}

	return append(problems, describeDifferences(want.Compare(got))...)
}

// describeDifferences combines all differences into a single problem, if there are any.
func describeDifferences(differences []string) []string {
	if len(differences) == 0 {
		return nil
	}

	list := report.Head(strings.Join(differences, "; "), 1500)

	return []string{fmt.Sprintf("%d differences: %s", len(differences), list)}
}

const receiveScript = `
$e = "$env:TEMP\b17.txt"
Start-Process rundll32.exe -ArgumentList 'shellbtrfs.dll,RecvSubvol {{l}}:\streams\{{file}} {{l}}:\' -Wait -RedirectStandardError $e
Get-Content $e -Raw
Remove-Item $e`

// receive makes Windows receive a stream, and returns any errors.
func receive(c *harness.Ctx, v *harness.Volume, file string) string {
	return strings.TrimSpace(c.MustRunPS(renderPS(receiveScript, v.Letter, "file", file), 20*time.Minute))
}

// checkReceivedByWindows receives the streams on another disk.
func (s *sendTest) checkReceivedByWindows(files image.Files) {
	whole := files["streams/4"]
	files["streams/cut"] = whole[:len(whole)*6/10]
	s.c.FS = btrfsfs.Btrfs{}
	target := s.c.NewVolume(harness.VolumeSpec{ID: "b17r", Size: 1 << 30, HostFiles: files})

	checkCutStream(s.c, target)

	var names, problems []string

	for i, stream := range sentStreams {
		out := receive(s.c, target, strconv.Itoa(i))

		if out != "" {
			problems = append(problems,
				fmt.Sprintf("Windows receiving stream %d, %s from %q: %s", i, stream.of, stream.from, out))

			break
		}

		names = append(names, stream.of)
	}

	_, received := readSnapshots(s.c, target, names)

	for _, name := range names {
		for _, problem := range s.compareReceived(name, received[name]) {
			problems = append(problems, name+" as received by Windows: "+problem)
		}
	}

	s.c.Expect(len(problems) == 0, "B17: %s", strings.Join(problems, "\n"))
	target.Done()
}

// checkCutStream checks that receiving a truncated stream doesn't leave anything behind.
func checkCutStream(c *harness.Ctx, v *harness.Volume) {
	out := receive(c, v, "cut")
	left := strings.TrimSpace(c.MustRunPS(renderPS(`@(Get-ChildItem {{l}}:\ -Force -Name |
    Where-Object { $_ -notmatch 'System Volume|RECYCLE' } | Sort-Object) -join ' '`, v.Letter), time.Minute))

	c.Expect(out != "" && left == "other streams",
		"B17: receiving a stream that was cut short said %q and left %q", out, left)
}

func (s *sendTest) compareReceived(name string, received *btrfsfs.Subvolume) []string {
	want := s.want[name]

	// files created by Linux don't have an ACL, but get one when they're created by Windows
	differences := slices.DeleteFunc(want.Compare(received), func(difference string) bool {
		return strings.HasSuffix(difference, `unexpected xattr "security.NTACL"`)
	})

	if received.UUID != want.UUID {
		differences = append(differences, "it isn't marked as received")
	}

	return describeDifferences(differences)
}
