// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:   "B46",
		Name: "btrfs-send-crowded",
		Run:  testSendCrowded,
		Title: "sending a file of thousands of cloned pieces, thousands of directories that can only be deleted together, " +
			"names with the same hash, and a path that doesn't fit into a stream",
	})
}

// testSendCrowded sends more at once than fits into the driver's buffer, which is about 1 MiB. Each piece
// takes over 100 bytes and each directory about 50.
func testSendCrowded(c *harness.Ctx) {
	const pieces, folders = 12000, 15000

	c.FS = btrfsfs.New("--subvol", "rw:work", "--subvol", "rw:long")
	v := c.NewVolume(harness.VolumeSpec{ID: "b46", Size: 1 << 30, HostFiles: image.Files{
		"work/file": []byte("there before"),
		"long/file": []byte("there before"),
	}})

	snapshot := func(of, name string) {
		runTool(c, "snapshot", fmt.Sprintf(`%s %s:\ %s ro`, v.Path(of), v.Letter, name))
	}

	runTool(c, "crowd", fmt.Sprintf("%s first %d %d", v.Path("work"), pieces, folders))
	snapshot("work", "s1")
	runTool(c, "crowd", fmt.Sprintf("%s second %d %d", v.Path("work"), pieces, folders))
	snapshot("work", "s2")

	runTool(c, "longpath", v.Path("long"))
	snapshot("long", "s3")
	runTool(c, "sendlong", v.Path("s3"))

	c.MustRunPS(fmt.Sprintf(`[void](mkdir %s:\streams, %[1]s:\churn)`, v.Letter), 5*time.Minute)
	runTool(c, "send", strings.Join([]string{v.Path(`streams\1`), v.Path("churn"), v.Path("s1")}, " "))
	runTool(c, "send", strings.Join([]string{v.Path(`streams\2`), v.Path("churn"), v.Path("s2"), v.Path("s1")}, " "))

	restored, want := readSnapshots(c, v, []string{"s1", "s2"})

	var (
		receiver btrfsfs.Receiver
		problems []string
	)

	for i, of := range []string{"s1", "s2"} {
		stream, err := os.ReadFile(filepath.Join(restored, "streams", fmt.Sprint(i+1)))

		c.Must(err, "reading the stream of %s", of)

		got, commands, err := receiver.Receive(stream)

		c.Must(err, "receiving %s", of)
		c.Logf("B46: %s: %d bytes, %v", of, len(stream), commands)

		for _, problem := range describeDifferences(want[of].Compare(got)) {
			problems = append(problems, of+": "+problem)
		}

		if i == 1 {
			c.Expect(commands["clone"] == pieces, "B46: %d pieces were cloned, not %d", commands["clone"], pieces)
		}
	}

	c.Expect(len(problems) == 0, "B46: %s", strings.Join(problems, "\n"))
	v.Done()
}
