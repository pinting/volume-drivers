// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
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

// commands tries the btrfs command on an array.
type commands struct {
	*array
	files image.Files // pushed into the subvolume "one"
	want  image.Tree  // what is on the volume in the end
}

func commandLine(c *harness.Ctx) {
	t := &commands{array: newArray(c, "b25", "single", 1), files: image.Files{}}

	t.mistakes()
	t.subvolumes()
	t.sendAndReceive()
	t.listing()
	t.deleting()
	t.expected()
	t.devices()
	t.seenByLinux()
}

// run runs btrfs with args ("@" is the drive), and wants an exit code and a pattern in what it prints.
func (t *commands) run(code int, pat, args string) string {
	args = strings.ReplaceAll(args, "@", t.letter+":")
	rc, out := t.c.Run(fmt.Sprintf(`cmd /c '%s %s 2>&1'`, btrfsfs.Command, args), 15*time.Minute)
	out = strings.TrimSpace(strings.ReplaceAll(out, "\r", ""))

	t.c.Expect(rc == code, "B25: btrfs %s: exit code %d, not %d\n%s", args, rc, code, out)
	t.c.Expect(regexp.MustCompile(`(?s)`+pat).MatchString(out), "B25: btrfs %s printed\n%s\nnot %s", args, out, pat)

	return out
}

func (t *commands) ps(script string) string {
	return strings.TrimSpace(t.c.MustRunPS(strings.ReplaceAll(script, "@", t.letter+":"), 5*time.Minute))
}

// mistakes tries what the command says of itself, and of mistakes.
func (t *commands) mistakes() {
	t.run(0, `WinBtrfs v\d`, "--version")
	t.run(0, `subvolume.*scrub`, "help")
	t.run(0, `usage: btrfs subvolume snapshot`, "subvolume snapshot --help")
	t.run(1, `unknown command 'nosuch'`, "nosuch")
	t.run(1, `not supported by WinBtrfs`, `filesystem defragment @\`)
	t.run(0, `^$`, `subvolume list @\`)
	t.run(1, `too few arguments.*usage: btrfs subvolume create`, "subvolume create")
	t.run(1, `ERROR: `, `filesystem df C:\`)
	t.run(1, `ERROR: `, `subvolume create @\no\such\folder`)
}

// subvolumes makes subvolumes and snapshots, and sets properties.
func (t *commands) subvolumes() {
	c := t.c

	t.run(0, `Create subvolume`, `subvolume create @\one "@\with space"`)
	t.run(0, `Create subvolume`, `su c -p @\a\b\nested`)
	t.run(1, `ERROR: `, `subvolume create @\one`)

	for i := range 40 {
		t.files[fmt.Sprintf("d%d/f%d.bin", i%4, i)] = pattern.Bytes(c.Seed, uint64(2500+i), 1+i*9973)
	}

	putFiles(c, t.letter, t.files, "one")
	t.run(0, `Create readonly snapshot`, `subvolume snapshot -r @\one @\snap1`)
	t.ps(`[IO.File]::WriteAllText('@\one\later.txt', 'later'); [IO.File]::Delete('@\one\d0\f0.bin')`)
	t.run(0, `Create readonly snapshot`, `subvolume snapshot -r @\one @\snap2`)
	t.run(0, `Create snapshot`, `subvolume snapshot @\snap1 @\writable`)
	c.Expect(t.ps(`try { [IO.File]::WriteAllText('@\snap1\x', 'x'); 'written' } catch { 'refused' }; [IO.File]::WriteAllText('@\writable\x', 'x')`) == "refused",
		"B25: a read-only snapshot was written to")

	t.run(0, `^ro=true$`, `property get @\snap1 ro`)
	t.run(0, `^ro=false$`, `property get -t subvol @\writable ro`)
	t.run(0, ``, `property set @\writable ro true`)
	t.run(0, `^ro=true$`, `property get @\writable ro`)
	t.run(0, ``, `property set @\writable ro false`)
	t.run(0, ``, `property set @\one\d1 compression zstd`)
	t.run(0, `compression=zstd`, `property get @\one\d1`)
	t.run(1, `invalid value`, `property set @\one\d1 compression rar`)
	t.run(0, `compression`, `property list @\one\d1`)

	one, two := t.run(0, `^\d+$`, `inspect-internal rootid @\one\d1`), t.run(0, `^\d+$`, `inspect-internal rootid @\snap1`)

	c.Expect(one != two, "B25: one and snap1 have the same ID, %s", one)
}

// sendAndReceive goes through files and through a pipe.
func (t *commands) sendAndReceive() {
	t.ps(`[void](mkdir @\back, @\piped)`)
	t.run(0, `At subvol`, `send -f C:\b25.1 @\snap1`)
	t.run(0, `At subvol`, `send -p @\snap1 -f C:\b25.2 @\snap2`)
	t.run(1, `not read-only`, `send -f C:\b25.3 @\one`)
	t.run(0, `At subvol snap1`, `receive -f C:\b25.1 @\back`)
	t.run(0, `At snapshot snap2`, `receive -f C:\b25.2 @\back`)
	t.run(0, ``, fmt.Sprintf(`-q send @\snap2 | %s receive @\piped`, btrfsfs.Command))
	t.ps(`Remove-Item C:\b25.*; if (Test-Path @\b25.3) { throw 'left behind' }`)
	t.run(0, ``, `reflink clone @\one\d3\f39.bin @\clone.bin`)
	t.run(1, `exists`, `reflink clone @\one\d3\f39.bin @\clone.bin`)
}

// listing tries the options of "subvolume list".
func (t *commands) listing() {
	c := t.c
	paths := func(args string) string {
		var p []string

		for _, m := range regexp.MustCompile(`(?m)^ID \d+ .*?path (.+)$`).FindAllStringSubmatch(t.run(0, ``, "subvolume list "+args), -1) {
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
	t.run(0, `ID \d+ gen \d+ cgen \d+ top level 5 otime 20\d\d-\d\d-\d\d \d\d:\d\d:\d\d path snap1`, `subvolume list -s @\`)
	t.run(0, `^ID\s+gen\s+parent\s+top level\s+path\s+--\s+---.*\d+\s+\d+\s+5\s+5\s+one`, `subvolume list -t -p @\`)
	want(`-C +999999 @\`, ``)
	t.run(1, `not a generation`, `subvolume list -G x @\`)
	t.run(1, `unrecognized sort key`, `subvolume list --sort=size @\`)
	t.run(1, `ERROR: `, `subvolume list C:\`)
}

// deleting removes subvolumes: not with a subvolume in it, unless that is asked for.
func (t *commands) deleting() {
	c := t.c

	t.run(0, `Create subvolume`, `subvolume create @\outer @\outer\inner`)
	t.run(1, `ERROR: `, `subvolume delete @\outer`)
	t.run(0, `Delete subvolume`, `subvolume delete -R @\outer`)
	t.run(0, `Delete subvolume.*\(commit\)`, `subvolume delete -c "@\with space"`)
	t.run(1, `ERROR: `, `subvolume delete @\one\d1`)

	list := t.run(0, ``, `subvolume list @\`)

	c.Expect(!strings.Contains(list, "outer") && !strings.Contains(list, "with space"), "B25: deleted subvolumes are in the list:\n%s", list)
	c.Expect(t.ps(`(Test-Path '@\outer'), (Test-Path '@\with space') -join ' '`) == "False False", "B25: deleted subvolumes are still there")
}

// expected puts together what is on the volume after all that.
func (t *commands) expected() {
	files := t.files.Tree()
	t.want = image.Tree{"clone.bin": files["d3/f39.bin"], "writable/x": image.BytesSHA256([]byte("x"))}

	for name, h := range files {
		for _, sub := range []string{"one", "snap1", "snap2", "writable", "back/snap1", "back/snap2", "piped/snap2"} {
			if name != "d0/f0.bin" || strings.HasSuffix(sub, "snap1") || sub == "writable" {
				t.want[sub+"/"+name] = h
			}
		}
	}

	for _, sub := range []string{"one", "snap2", "back/snap2", "piped/snap2"} {
		t.want[sub+"/later.txt"] = image.BytesSHA256([]byte("later"))
	}
}

// devices uses the commands of the file system and its devices; in the end it is on the second one alone.
func (t *commands) devices() {
	c := t.c

	t.run(0, ``, `filesystem label @\ "b25 label"`)
	t.run(0, `^b25 label$`, `filesystem label @\`)
	t.run(0, `label=b25 label`, `property get -t filesystem @\ label`)
	t.run(0, ``, `fi sy @\`)
	t.run(0, `Data, single: total=.*Metadata, .*used=`, `filesystem df @\`)
	t.run(0, `Label: 'b25 label'.*Total devices 1 .*devid +1 size`, `filesystem show @\`)

	for i := 2; i <= 3; i++ {
		t.run(0, ``, fmt.Sprintf(`device add disk%d @\`, t.plugIn(i)))
	}

	deviceIDs(c, t.array, 1, 2, 3)
	t.run(0, `Unallocated:`, `filesystem usage @\`)
	t.run(0, `, ID: 1.*, ID: 2.*, ID: 3`, `device usage @\`)
	t.run(0, `write_io_errs +0.*corruption_errs +0`, `device stats -c @\`)
	t.run(0, `had to relocate \d+ chunk`, `balance start --full-balance @\`)
	t.run(0, `had to relocate \d+ chunk`, `balance start -dusage=100 @\`)
	t.run(0, `No balance found`, `balance status @\`)
	t.run(0, `no errors found`, `scrub start -B @\`)
	t.run(0, `Status: +finished.*no errors found`, `scrub status @\`)
	t.run(0, ``, `scrub start @\`)
	c.Run(fmt.Sprintf(`cmd /c '%s scrub cancel %s:\ 2>&1'`, btrfsfs.Command, t.letter), time.Minute) // (it may have ended)
	t.run(0, `Resize device id 3`, `filesystem resize 3:-100M @\`)
	t.run(0, `Resize device id 3`, `filesystem resize 3:max @\`)
	t.run(0, ``, `device remove 1 @\`)
	t.run(0, ``, `device delete 3 @\`)
	deviceIDs(c, t.array, 2)
	t.run(1, `ERROR: `, `device remove 2 @\`)
}

// seenByLinux compares the volume, and what the list of subvolumes says, with what Linux' tools read from the disk.
func (t *commands) seenByLinux() {
	c := t.c

	t.forget()
	t.expect(t.want, "after all commands")
	t.run(0, ``, `filesystem sync @\`)

	list := t.run(0, ``, `subvolume list -c -u -q -R @\`)

	t.dismount()
	c.Detach("b25a2")
	c.Detach("b25a3")

	disk := t.added(2)

	expectHostFiles(c, disk, t.want, "in the end")

	dump, err := btrfsfs.DumpTree("root", disk)

	c.Must(err, "reading the root tree")

	onDisk := strings.Join(dump, "\n")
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

	r, err := hostexec.Run(nil, 0, "btrfs", "filesystem", "label", disk)

	c.Must(err, "reading the label")
	c.Expect(strings.TrimSpace(r.Output()) == "b25 label", "B25: Linux reads the label as %s", report.Head(r.Output(), 200))
}
