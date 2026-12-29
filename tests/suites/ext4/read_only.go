// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:    "E14",
		Name:  "ext4-readonly",
		Run:   testReadOnly,
		Title: "read-only mounts refuse every mutation (create, write, delete, rename, attributes, times, labels) and leave the disk image bit-identical",
	})
}

// mutations are different ways of changing a volume. The last ones remove things that are needed by
// the others.
var mutations = []struct {
	name   string
	script string
}{
	{name: "create", script: `[IO.File]::Create('{{l}}:\new.txt').Close()`},
	{name: "mkdir", script: `[IO.Directory]::CreateDirectory('{{l}}:\newdir') | Out-Null`},
	{name: "write", script: `$f = [IO.File]::Open('{{l}}:\a.txt', 'Open', 'Write'); $f.Close()`},
	{name: "append", script: `[IO.File]::AppendAllText('{{l}}:\a.txt', 'x')`},
	{name: "attributes", script: `[IO.File]::SetAttributes('{{l}}:\a.txt', 'Hidden')`},
	{name: "times", script: `[IO.File]::SetLastWriteTime('{{l}}:\a.txt', [DateTime]::Now)`},
	{name: "rmdir", script: `[IO.Directory]::Delete('{{l}}:\emptydir')`},
	{name: "label", script: `cmd /c "label {{l}}: NEWLABEL" 2>&1 | Out-Null; if ($LASTEXITCODE -eq 0) { 'ok' } else { throw 'refused' }`},
	{name: "overwrite", script: `[IO.File]::WriteAllText('{{l}}:\tiny', 'y')`},
	{name: "rename", script: `[IO.File]::Move('{{l}}:\a.txt', '{{l}}:\b.txt')`},
	{name: "delete", script: `[IO.File]::Delete('{{l}}:\tiny')`},
}

func testReadOnly(c *harness.Ctx) {
	source := prepareSource(c, ext4img.Opts{SmallFiles: 20}, "small-x")
	d := newDisk(c, "e14", "E14", makePartition(c, "e14", source, 64))
	hash := hashImage(c, d.path)

	d.attach(harness.DiskOpts{ReadOnly: true})
	checkMutations(d, "refused")

	info := d.runPS(`fsutil fsinfo volumeinfo {{l}}: | Out-String`, time.Minute)

	c.Expect(strings.Contains(info, "Is ReadOnly"), "E14 volumeinfo missing Is ReadOnly:\n%s", info)
	c.Detach(d.id)
	checkUnchanged(c, d.path, hash, "E14 read-only")

	// Check that all of them do work on a writable disk.
	d.attach(harness.DiskOpts{})
	checkMutations(d, "allowed")
	d.eject()
	d.finishClean()
}

func checkMutations(d *testDisk, want string) {
	for _, mutation := range mutations {
		out := d.runPS("try { "+mutation.script+"; 'RESULT=allowed' } catch { 'RESULT=refused ' + $_.Exception.Message }", 2*time.Minute)

		d.c.Expect(strings.Contains(out, "RESULT="+want), "E14: %s should have been %s:\n%s", mutation.name, want, out)
	}
}
