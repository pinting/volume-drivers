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
	register(harness.Test{
		ID:      "B25",
		Name:    "btrfs-command",
		OnlyEnc: "none",
		Run:     testCommand,
		Title: "the btrfs command: every command of it, what it prints and its exit codes, also of mistakes; Linux finds the file system " +
			"that it was used on whole, with the label, the snapshots and the received subvolumes",
	})
}

// commandTest tests the btrfs command on an array.
type commandTest struct {
	*array
	files image.Files // copied to the subvolume "one"
	want  image.Tree  // what should be on the volume at the end
}

func testCommand(c *harness.Ctx) {
	t := &commandTest{array: newArray(c, "b25", "single", 1), files: image.Files{}}

	t.checkMistakes()
	t.checkSubvolumes()
	t.checkSendReceive()
	t.checkListing()
	t.checkDeleting()
	t.buildExpected()
	t.checkDevices()
	t.checkOnLinux()
}

// run runs btrfs, replacing "@" in args with the drive, and checks the exit code and that the
// output matches a pattern.
func (t *commandTest) run(code int, pat, args string) string {
	args = strings.ReplaceAll(args, "@", t.letter+":")
	rc, out := t.c.Run(fmt.Sprintf(`cmd /c '%s %s 2>&1'`, btrfsfs.ToolPath, args), 15*time.Minute)
	out = strings.TrimSpace(strings.ReplaceAll(out, "\r", ""))

	t.c.Expect(rc == code, "B25: btrfs %s: exit code %d, not %d\n%s", args, rc, code, out)
	t.c.Expect(regexp.MustCompile(`(?s)`+pat).MatchString(out), "B25: btrfs %s printed\n%s\nnot %s", args, out, pat)

	return out
}

func (t *commandTest) runPS(script string) string {
	return strings.TrimSpace(t.c.MustRunPS(strings.ReplaceAll(script, "@", t.letter+":"), 5*time.Minute))
}

// checkMistakes tests the help and what happens for invalid arguments.
func (t *commandTest) checkMistakes() {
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

// checkSubvolumes creates subvolumes and snapshots, and sets properties.
func (t *commandTest) checkSubvolumes() {
	t.run(0, `Create subvolume`, `subvolume create @\one "@\with space"`)
	t.run(0, `Create subvolume`, `su c -p @\a\b\nested`)
	t.run(1, `ERROR: `, `subvolume create @\one`)

	for i := range 40 {
		t.files[fmt.Sprintf("d%d/f%d.bin", i%4, i)] = pattern.Bytes(t.c.Seed, uint64(2500+i), 1+i*9973)
	}

	putFiles(t.c, t.letter, t.files, "one")
	t.checkSnapshots()
	t.checkProperties()

	one := t.run(0, `^\d+$`, `inspect-internal rootid @\one\d1`)
	snapshot := t.run(0, `^\d+$`, `inspect-internal rootid @\snap1`)

	t.c.Expect(one != snapshot, "B25: one and snap1 have the same ID, %s", one)
}

func (t *commandTest) checkSnapshots() {
	t.run(0, `Create readonly snapshot`, `subvolume snapshot -r @\one @\snap1`)
	t.runPS(`[IO.File]::WriteAllText('@\one\later.txt', 'later'); [IO.File]::Delete('@\one\d0\f0.bin')`)
	t.run(0, `Create readonly snapshot`, `subvolume snapshot -r @\one @\snap2`)
	t.run(0, `Create snapshot`, `subvolume snapshot @\snap1 @\writable`)

	got := t.runPS(`try { [IO.File]::WriteAllText('@\snap1\x', 'x'); 'written' } catch { 'refused' }
[IO.File]::WriteAllText('@\writable\x', 'x')`)

	t.c.Expect(got == "refused", "B25: a read-only snapshot was written to")
}

func (t *commandTest) checkProperties() {
	t.run(0, `^ro=true$`, `property get @\snap1 ro`)
	t.run(0, `^ro=false$`, `property get -t subvol @\writable ro`)
	t.run(0, ``, `property set @\writable ro true`)
	t.run(0, `^ro=true$`, `property get @\writable ro`)
	t.run(0, ``, `property set @\writable ro false`)
	t.run(0, ``, `property set @\one\d1 compression zstd`)
	t.run(0, `compression=zstd`, `property get @\one\d1`)
	t.run(1, `invalid value`, `property set @\one\d1 compression rar`)
	t.run(0, `compression`, `property list @\one\d1`)
}

// checkSendReceive tests sending and receiving using files and a pipe.
func (t *commandTest) checkSendReceive() {
	t.runPS(`[void](mkdir @\back, @\piped)`)
	t.run(0, `At subvol`, `send -f C:\b25.1 @\snap1`)
	t.run(0, `At subvol`, `send -p @\snap1 -f C:\b25.2 @\snap2`)
	t.run(1, `not read-only`, `send -f C:\b25.3 @\one`)
	t.run(0, `At subvol snap1`, `receive -f C:\b25.1 @\back`)
	t.run(0, `At snapshot snap2`, `receive -f C:\b25.2 @\back`)
	t.run(0, ``, fmt.Sprintf(`-q send @\snap2 | %s receive @\piped`, btrfsfs.ToolPath))
	t.runPS(`Remove-Item C:\b25.*; if (Test-Path @\b25.3) { throw 'left behind' }`)
	t.run(0, ``, `reflink clone @\one\d3\f39.bin @\clone.bin`)
	t.run(1, `exists`, `reflink clone @\one\d3\f39.bin @\clone.bin`)
}

var listedPathRE = regexp.MustCompile(`(?m)^ID \d+ .*?path (.+)$`)

// listPaths returns the paths printed by "subvolume list".
func (t *commandTest) listPaths(args string) string {
	var paths []string

	for _, found := range listedPathRE.FindAllStringSubmatch(t.run(0, ``, "subvolume list "+args), -1) {
		paths = append(paths, found[1])
	}

	return strings.Join(paths, "|")
}

// checkListing tests the options of "subvolume list".
func (t *commandTest) checkListing() {
	const all = `one|with space|a\b\nested|snap1|snap2|writable|back\snap1|back\snap2|piped\snap2`

	for _, list := range []struct{ args, want string }{
		{args: `@\`, want: all},
		{args: `@\one\d1`, want: all},
		{args: `-o @\one`, want: ``},
		{args: `-C +999999 @\`, want: ``},
		{
			args: `--sort=-path @\`,
			want: `writable|with space|snap2|snap1|piped\snap2|one|back\snap2|back\snap1|a\b\nested`,
		},
	} {
		got := t.listPaths(list.args)

		t.c.Expect(got == list.want, "B25: btrfs subvolume list %s: %s, not %s", list.args, got, list.want)
	}

	snapshots, readOnly := t.listPaths(`-s @\`), t.listPaths(`-r @\`)

	t.c.Expect(strings.HasPrefix(snapshots, "snap1|snap2|writable") && !strings.Contains(snapshots, "one"),
		"B25: subvolume list -s: %s", snapshots)

	t.c.Expect(strings.HasPrefix(readOnly, "snap1|snap2|back") && !strings.Contains(readOnly, "writable"),
		"B25: subvolume list -r: %s", readOnly)

	t.run(0, `ID \d+ gen \d+ cgen \d+ top level 5 otime 20\d\d-\d\d-\d\d \d\d:\d\d:\d\d path snap1`, `subvolume list -s @\`)
	t.run(0, `^ID\s+gen\s+parent\s+top level\s+path\s+--\s+---.*\d+\s+\d+\s+5\s+5\s+one`, `subvolume list -t -p @\`)
	t.run(1, `not a generation`, `subvolume list -G x @\`)
	t.run(1, `unrecognized sort key`, `subvolume list --sort=size @\`)
	t.run(1, `ERROR: `, `subvolume list C:\`)
}

// checkDeleting deletes subvolumes. If one contains another subvolume this should only work if it
// was explicitly requested.
func (t *commandTest) checkDeleting() {
	c := t.c

	t.run(0, `Create subvolume`, `subvolume create @\outer @\outer\inner`)
	t.run(1, `ERROR: `, `subvolume delete @\outer`)
	t.run(0, `Delete subvolume`, `subvolume delete -R @\outer`)
	t.run(0, `Delete subvolume.*\(commit\)`, `subvolume delete -c "@\with space"`)
	t.run(1, `ERROR: `, `subvolume delete @\one\d1`)

	list := t.run(0, ``, `subvolume list @\`)

	c.Expect(!strings.Contains(list, "outer") && !strings.Contains(list, "with space"),
		"B25: deleted subvolumes are in the list:\n%s", list)

	c.Expect(t.runPS(`(Test-Path '@\outer'), (Test-Path '@\with space') -join ' '`) == "False False",
		"B25: deleted subvolumes are still there")
}

// buildExpected works out what should be on the volume after all of this.
func (t *commandTest) buildExpected() {
	files := t.files.Hash()
	t.want = image.Tree{"clone.bin": files["d3/f39.bin"], "writable/x": image.HashBytes([]byte("x"))}

	for name, h := range files {
		for _, sub := range []string{"one", "snap1", "snap2", "writable", "back/snap1", "back/snap2", "piped/snap2"} {
			if name != "d0/f0.bin" || strings.HasSuffix(sub, "snap1") || sub == "writable" {
				t.want[sub+"/"+name] = h
			}
		}
	}

	for _, sub := range []string{"one", "snap2", "back/snap2", "piped/snap2"} {
		t.want[sub+"/later.txt"] = image.HashBytes([]byte("later"))
	}
}

// checkDevices tests the commands for the filesystem and its devices. At the end the filesystem is
// only on the second one.
func (t *commandTest) checkDevices() {
	t.run(0, ``, `filesystem label @\ "b25 label"`)
	t.run(0, `^b25 label$`, `filesystem label @\`)
	t.run(0, `label=b25 label`, `property get -t filesystem @\ label`)
	t.run(0, ``, `fi sy @\`)
	t.run(0, `Data, single: total=.*Metadata, .*used=`, `filesystem df @\`)
	t.run(0, `Label: 'b25 label'.*Total devices 1 .*devid +1 size`, `filesystem show @\`)

	for i := 2; i <= 3; i++ {
		t.run(0, ``, fmt.Sprintf(`device add disk%d @\`, t.plugInNew(i)))
	}

	checkDevices(t.c, t.array, 1, 2, 3)
	t.checkMaintenance()
	t.run(0, `Resize device id 3`, `filesystem resize 3:-100M @\`)
	t.run(0, `Resize device id 3`, `filesystem resize 3:max @\`)
	t.run(0, ``, `device remove 1 @\`)
	t.run(0, ``, `device delete 3 @\`)
	checkDevices(t.c, t.array, 2)
	t.run(1, `ERROR: `, `device remove 2 @\`)
}

// checkMaintenance tests the commands for showing devices, balancing and scrubbing, using three
// devices.
func (t *commandTest) checkMaintenance() {
	t.run(0, `Unallocated:`, `filesystem usage @\`)
	t.run(0, `, ID: 1.*, ID: 2.*, ID: 3`, `device usage @\`)
	t.run(0, `write_io_errs +0.*corruption_errs +0`, `device stats -c @\`)
	t.run(0, `had to relocate \d+ chunk`, `balance start --full-balance @\`)
	t.run(0, `had to relocate \d+ chunk`, `balance start -dusage=100 @\`)
	t.run(0, `No balance found`, `balance status @\`)
	t.run(0, `no errors found`, `scrub start -B @\`)
	t.run(0, `Status: +finished.*no errors found`, `scrub status @\`)
	t.run(0, ``, `scrub start @\`)

	// it might have finished already
	t.c.Run(fmt.Sprintf(`cmd /c '%s scrub cancel %s:\ 2>&1'`, btrfsfs.ToolPath, t.letter), time.Minute)
}

// checkOnLinux compares the volume and the output of "subvolume list" with what Linux's tools find
// on the disk.
func (t *commandTest) checkOnLinux() {
	t.remount()
	t.checkFiles(t.want, "after all commands")
	t.run(0, ``, `filesystem sync @\`)

	list := t.run(0, ``, `subvolume list -c -u -q -R @\`)

	t.dismount()
	t.c.Detach("b25a2")
	t.c.Detach("b25a3")

	disk := t.getAddedImage(2)

	checkHostFiles(t.c, disk, t.want, "in the end")
	t.checkListOnDisk(list, disk)

	result, err := hostexec.Run(nil, 0, "btrfs", "filesystem", "label", disk)

	t.c.Must(err, "reading the label")
	t.c.Expect(strings.TrimSpace(result.Output()) == "b25 label",
		"B25: Linux reads the label as %s", report.Head(result.Output(), 200))
}

var listedSubvolumeRE = regexp.MustCompile(`(?m)^ID (\d+) gen (\d+) cgen (\d+) top level (\d+) ` +
	`parent_uuid (\S+) received_uuid (\S+) uuid (\S+) path (.+?)\r?$`)

// checkListOnDisk compares each subvolume in the list with the root tree.
func (t *commandTest) checkListOnDisk(list, disk string) {
	dump, err := btrfsfs.DumpTree("root", disk)

	t.c.Must(err, "reading the root tree")

	onDisk := strings.Join(dump, "\n")
	lines := listedSubvolumeRE.FindAllStringSubmatch(list, -1)

	t.c.Expect(len(lines) == 8 && len(lines) == strings.Count(onDisk, "ROOT_BACKREF"), "B25: subvolume list:\n%s", list)

	for _, line := range lines {
		id, parent, path := line[1], strings.Replace(line[4], "5", "(?:5|FS_TREE)", 1), line[8]
		name := findField(onDisk, `(?s)key \(`+id+` ROOT_BACKREF `+parent+`\)[^\n]*\n[^\n]*? name ([^\n]+)`)

		t.c.Expect(name != "" && path[strings.LastIndex(path, `\`)+1:] == name,
			"B25: not the name or the parent on the disk: %s", line[0])

		item := findField(onDisk, `(?s)(key \(`+id+` ROOT_ITEM .*?\n\titem )`)

		for i, field := range map[int]string{
			2: "generation",
			3: "otransid",
			5: "parent_uuid",
			6: "received_uuid",
			7: "uuid",
		} {
			value := strings.TrimSuffix(field+" "+line[i], " -") // the list prints "-" if there's no UUID, for which dump-tree prints zeroes

			t.c.Expect(regexp.MustCompile(`\b`+value+`\b`).MatchString(item),
				"B25: %s: the disk has something else than %q:\n%s", line[0], value, item)
		}
	}
}
