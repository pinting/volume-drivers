// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	harness.Register(harness.Test{
		ID:      "B25",
		Name:    "btrfs-command",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     commandLine,
		Title: "the btrfs command: every command of it, what it prints and its exit codes, also of mistakes; Linux finds the file system " +
			"that it was used on whole, with the label, the snapshots and the received subvolumes",
	})
}

func commandLine(c *harness.Ctx) {
	dumps := c.Bugchecks()
	a := newArray(c, "b25", "single", 1)
	// run runs btrfs with args (%[1]s is the drive), and wants an exit code and a pattern in what it prints
	run := func(code int, pat, args string) string {
		args = strings.ReplaceAll(args, "@", a.letter+":")
		rc, out := c.Run(fmt.Sprintf(`cmd /c '%s %s 2>&1'`, btrfsfs.Command, args), 15*time.Minute)
		out = strings.TrimSpace(strings.ReplaceAll(out, "\r", ""))
		c.Expect(rc == code, "B25: btrfs %s: exit code %d, not %d\n%s", args, rc, code, out)
		c.Expect(regexp.MustCompile(`(?s)`+pat).MatchString(out), "B25: btrfs %s printed\n%s\nnot %s", args, out, pat)
		return out
	}
	ps := func(script string) string {
		return strings.TrimSpace(c.MustPS(strings.ReplaceAll(script, "@", a.letter+":"), 5*time.Minute))
	}

	// what it says of itself, and of mistakes
	run(0, `WinBtrfs v\d`, "--version")
	run(0, `subvolume.*scrub`, "help")
	run(0, `usage: btrfs subvolume snapshot`, "subvolume snapshot --help")
	run(1, `unknown command 'nosuch'`, "nosuch")
	run(1, `not supported by WinBtrfs`, `filesystem defragment @\`)
	run(0, `^$`, `subvolume list @\`)
	run(1, `too few arguments.*usage: btrfs subvolume create`, "subvolume create")
	run(1, `ERROR: `, `filesystem df C:\`)
	run(1, `ERROR: `, `subvolume create @\no\such\folder`)

	// subvolumes, snapshots, properties
	run(0, `Create subvolume`, `subvolume create @\one "@\with space"`)
	run(0, `Create subvolume`, `su c -p @\a\b\nested`)
	run(1, `ERROR: `, `subvolume create @\one`)
	files := image.Files{}
	for i := range 40 {
		files[fmt.Sprintf("d%d/f%d.bin", i%4, i)] = pattern.Bytes(c.Seed, uint64(2500+i), 1+i*9973)
	}
	c.Must(files.Write(c.Path("b25")), "writing files")
	defer os.RemoveAll(c.Path("b25"))
	c.Must(c.G.PushTree(c.Path("b25"), a.letter+`:\pushed`), "pushing files") // (it replaces the folder: not \one itself)
	ps(`Get-ChildItem @\pushed | Move-Item -Destination @\one; [IO.Directory]::Delete('@\pushed')`)
	run(0, `Create readonly snapshot`, `subvolume snapshot -r @\one @\snap1`)
	ps(`[IO.File]::WriteAllText('@\one\later.txt', 'later'); [IO.File]::Delete('@\one\d0\f0.bin')`)
	run(0, `Create readonly snapshot`, `subvolume snapshot -r @\one @\snap2`)
	run(0, `Create snapshot`, `subvolume snapshot @\snap1 @\writable`)
	c.Expect(ps(`try { [IO.File]::WriteAllText('@\snap1\x', 'x'); 'written' } catch { 'refused' }; [IO.File]::WriteAllText('@\writable\x', 'x')`) == "refused",
		"B25: a read-only snapshot was written to")
	run(0, `^ro=true$`, `property get @\snap1 ro`)
	run(0, `^ro=false$`, `property get -t subvol @\writable ro`)
	run(0, ``, `property set @\writable ro true`)
	run(0, `^ro=true$`, `property get @\writable ro`)
	run(0, ``, `property set @\writable ro false`)
	run(0, ``, `property set @\one\d1 compression zstd`)
	run(0, `compression=zstd`, `property get @\one\d1`)
	run(1, `invalid value`, `property set @\one\d1 compression rar`)
	run(0, `compression`, `property list @\one\d1`)
	one, two := run(0, `^\d+$`, `inspect-internal rootid @\one\d1`), run(0, `^\d+$`, `inspect-internal rootid @\snap1`)
	c.Expect(one != two, "B25: one and snap1 have the same ID, %s", one)

	// sending and receiving, through files and through a pipe
	ps(`[void](mkdir @\back, @\piped)`)
	run(0, `At subvol`, `send -f C:\b25.1 @\snap1`)
	run(0, `At subvol`, `send -p @\snap1 -f C:\b25.2 @\snap2`)
	run(1, `not read-only`, `send -f C:\b25.3 @\one`)
	run(0, `At subvol snap1`, `receive -f C:\b25.1 @\back`)
	run(0, `At snapshot snap2`, `receive -f C:\b25.2 @\back`)
	run(0, ``, fmt.Sprintf(`-q send @\snap2 | %s receive @\piped`, btrfsfs.Command))
	ps(`Remove-Item C:\b25.*; if (Test-Path @\b25.3) { throw 'left behind' }`)
	run(0, ``, `reflink clone @\one\d3\f39.bin @\clone.bin`)
	run(1, `exists`, `reflink clone @\one\d3\f39.bin @\clone.bin`)

	want := image.Tree{"clone.bin": files.Tree()["d3/f39.bin"], "writable/x": image.BytesSHA256([]byte("x"))}
	for name, h := range files.Tree() {
		for _, sub := range []string{"one", "snap1", "snap2", "writable", "back/snap1", "back/snap2", "piped/snap2"} {
			if name != "d0/f0.bin" || strings.HasSuffix(sub, "snap1") || sub == "writable" {
				want[sub+"/"+name] = h
			}
		}
	}
	for _, sub := range []string{"one", "snap2", "back/snap2", "piped/snap2"} {
		want[sub+"/later.txt"] = image.BytesSHA256([]byte("later"))
	}

	listSubvolumes(c, run)

	// deleting: not with a subvolume in it, unless that is asked for
	run(0, `Create subvolume`, `subvolume create @\outer @\outer\inner`)
	run(1, `ERROR: `, `subvolume delete @\outer`)
	run(0, `Delete subvolume`, `subvolume delete -R @\outer`)
	run(0, `Delete subvolume.*\(commit\)`, `subvolume delete -c "@\with space"`)
	run(1, `ERROR: `, `subvolume delete @\one\d1`)
	list := run(0, ``, `subvolume list @\`)
	c.Expect(!strings.Contains(list, "outer") && !strings.Contains(list, "with space"), "B25: deleted subvolumes are in the list:\n%s", list)
	c.Expect(ps(`(Test-Path '@\outer'), (Test-Path '@\with space') -join ' '`) == "False False", "B25: deleted subvolumes are still there")

	// the file system and its devices
	run(0, ``, `filesystem label @\ "b25 label"`)
	run(0, `^b25 label$`, `filesystem label @\`)
	run(0, `label=b25 label`, `property get -t filesystem @\ label`)
	run(0, ``, `fi sy @\`)
	run(0, `Data, single: total=.*Metadata, .*used=`, `filesystem df @\`)
	run(0, `Label: 'b25 label'.*Total devices 1 .*devid +1 size`, `filesystem show @\`)
	disk := func(i int) string { return c.Path(fmt.Sprintf("b25_added%d.img", i)) }
	for i := 2; i <= 3; i++ {
		c.Must(image.Sparse(disk(i), 384*mib), "making a disk")
		n := c.Attach(fmt.Sprintf("b25a%d", i), disk(i), harness.DiskOpts{})
		run(0, ``, fmt.Sprintf(`device add disk%d @\`, n))
	}
	deviceIDs(c, a, 1, 2, 3)
	run(0, `Unallocated:`, `filesystem usage @\`)
	run(0, `, ID: 1.*, ID: 2.*, ID: 3`, `device usage @\`)
	run(0, `write_io_errs +0.*corruption_errs +0`, `device stats -c @\`)
	run(0, `had to relocate \d+ chunk`, `balance start --full-balance @\`)
	run(0, `had to relocate \d+ chunk`, `balance start -dusage=100 @\`)
	run(0, `No balance found`, `balance status @\`)
	run(0, `no errors found`, `scrub start -B @\`)
	run(0, `Status: +finished.*no errors found`, `scrub status @\`)
	run(0, ``, `scrub start @\`)
	c.Run(fmt.Sprintf(`cmd /c '%s scrub cancel %s:\ 2>&1'`, btrfsfs.Command, a.letter), time.Minute) // (it may have ended)
	run(0, `Resize device id 3`, `filesystem resize 3:-100M @\`)
	run(0, `Resize device id 3`, `filesystem resize 3:max @\`)
	run(0, ``, `device remove 1 @\`)
	run(0, ``, `device delete 3 @\`)
	deviceIDs(c, a, 2)
	run(1, `ERROR: `, `device remove 2 @\`)

	a.forget()
	a.expect(want, "after all commands")
	run(0, ``, `filesystem sync @\`)
	list = run(0, ``, `subvolume list -c -u -q -R @\`)
	a.dismount()
	c.Detach("b25a2")
	c.Detach("b25a3")
	c.HostCheckFS(disk(2), "B25")
	got := c.HostReadFS(disk(2))
	for n, h := range want {
		c.Expect(got[n] == h, "B25: Linux finds %s as %q, not %s", n, got[n], h)
	}
	// what Linux' tools read from the disk about the subvolumes is what the list said
	r, err := hostexec.Must(nil, "btrfs", "inspect-internal", "dump-tree", "-t", "root", disk(2))
	c.Must(err, "reading the root tree")
	onDisk := string(r.Stdout)
	lines := regexp.MustCompile(`(?m)^ID (\d+) gen (\d+) cgen (\d+) top level (\d+) parent_uuid (\S+) received_uuid (\S+) uuid (\S+) path (.+?)\r?$`).
		FindAllStringSubmatch(list, -1)
	c.Expect(len(lines) == 8 && len(lines) == strings.Count(onDisk, "ROOT_BACKREF"), "B25: subvolume list:\n%s", list)
	for _, l := range lines {
		item := regexp.MustCompile(`(?s)key \(` + l[1] + ` ROOT_ITEM .*?\n\titem `).FindString(onDisk)
		ref := regexp.MustCompile(`(?s)key \(` + l[1] + ` ROOT_BACKREF ` + strings.Replace(l[4], "5", "(5|FS_TREE)", 1) + `\)[^\n]*\n[^\n]*? name ([^\n]+)`).
			FindStringSubmatch(onDisk)
		c.Expect(ref != nil && l[8][strings.LastIndex(l[8], `\`)+1:] == ref[len(ref)-1], "B25: not the name or the parent on the disk: %s", l[0])
		for _, field := range []string{"generation " + l[2], "otransid " + l[3], "parent_uuid " + l[5], "received_uuid " + l[6], "uuid " + l[7]} {
			field = strings.TrimSuffix(field, " -") // (dump-tree shows a UUID of zeros)
			c.Expect(regexp.MustCompile(`\b`+field+`\b`).MatchString(item), "B25: %s: the disk has something else than %q:\n%s", l[0], field, item)
		}
	}
	r, err = hostexec.Run(nil, 0, "btrfs", "filesystem", "label", disk(2))
	c.Must(err, "reading the label")
	c.Expect(strings.TrimSpace(r.Output()) == "b25 label", "B25: Linux reads the label as %s", report.Head(r.Output(), 200))
	c.ExpectNoNewBugchecks(dumps)
}

// listSubvolumes tries the options of "subvolume list".
func listSubvolumes(c *harness.Ctx, run func(code int, pat, args string) string) {
	paths := func(args string) string {
		var p []string
		for _, m := range regexp.MustCompile(`(?m)^ID \d+ .*?path (.+)$`).FindAllStringSubmatch(run(0, ``, "subvolume list "+args), -1) {
			p = append(p, m[1])
		}
		return strings.Join(p, "|")
	}
	want := func(args, paths_ string) {
		got := paths(args)
		c.Expect(got == paths_, "B25: btrfs subvolume list %s: %s, not %s", args, got, paths_)
	}
	want(`@\`, `one|with space|a\b\nested|snap1|snap2|writable|back\snap1|back\snap2|piped\snap2`)
	want(`@\one\d1`, `one|with space|a\b\nested|snap1|snap2|writable|back\snap1|back\snap2|piped\snap2`)
	want(`-o @\one`, ``)
	want(`--sort=-path @\`, `writable|with space|snap2|snap1|piped\snap2|one|back\snap2|back\snap1|a\b\nested`)
	snapshots, readonly := paths(`-s @\`), paths(`-r @\`)
	c.Expect(strings.HasPrefix(snapshots, "snap1|snap2|writable") && !strings.Contains(snapshots, "one"), "B25: subvolume list -s: %s", snapshots)
	c.Expect(strings.HasPrefix(readonly, "snap1|snap2|back") && !strings.Contains(readonly, "writable"), "B25: subvolume list -r: %s", readonly)
	run(0, `ID \d+ gen \d+ cgen \d+ top level 5 otime 20\d\d-\d\d-\d\d \d\d:\d\d:\d\d path snap1`, `subvolume list -s @\`)
	run(0, `^ID\s+gen\s+parent\s+top level\s+path\s+--\s+---.*\d+\s+\d+\s+5\s+5\s+one`, `subvolume list -t -p @\`)
	want(`-C +999999 @\`, ``)
	run(1, `not a generation`, `subvolume list -G x @\`)
	run(1, `unrecognized sort key`, `subvolume list --sort=size @\`)
	run(1, `ERROR: `, `subvolume list C:\`)
}
