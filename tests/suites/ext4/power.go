// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
)

func init() {
	register(harness.Test{
		ID:      "E18",
		Name:    "ext4-hibernation",
		Run:     testHibernation,
		Reboots: true,
		Title:   "hibernation and fast startup: volumes are mounted read-only while either is on; ones mounted before are dismounted clean first; what Linux changes on them meanwhile is what Windows sees, and isn't overwritten",
	})
}

// linuxOn changes the file system on an unplugged disk the way another system would: with
// blocks, inodes and directory entries freed and taken that Windows knew otherwise.
func linuxOn(c *harness.Ctx, disk, tag string) {
	part := disk + "?offset=1048576"
	text := c.Path("e18_" + tag + ".txt")

	c.Must(os.WriteFile(text, []byte(strings.Repeat("linux "+tag+"\n", 100000)), 0o644), "writing %s", text)

	defer os.Remove(text)

	script := c.Path("e18_" + tag + ".debugfs")

	c.Must(os.WriteFile(script, []byte(strings.Join([]string{"rm /old_" + tag + ".bin", "write " + text + " from_" + tag + ".txt",
		"mkdir /linux_" + tag, "cd /linux_" + tag, "write " + text + " file.txt", ""}, "\n")), 0o644), "writing %s", script)

	defer os.Remove(script)

	dbg, err := exec.Command("debugfs", "-w", "-f", script, part).CombinedOutput()

	c.Must(err, "debugfs on %s: %s", part, dbg)
	c.Logf("E18 changed on the host:\n%s", report.Tail(string(dbg), 1000))
	expectClean(c, part, "after the changes made on the host")
}

// recovered turns a failed check into an error: the machine has to be started again first.
func recovered(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("%v", r)
	}
}

// sleeper is a volume that hibernation finds mounted.
type sleeper struct{ id, disk, letter string }

// powerOff is a way to turn Windows off with its memory saved: the volumes, and what was going on on them.
type powerOff struct {
	*harness.Ctx
	tag, command string
	fastStartup  bool
	vols         []*sleeper
}

func testHibernation(c *harness.Ctx) {
	c.RequireHibernation()

	// an internal disk and a USB one
	vols := []*sleeper{{id: "e18n"}, {id: "e18u"}}

	for i, v := range vols {
		v.disk, _, v.letter = attachSingleExt4(c, v.id, mkfsExt4(c, v.id, "", 256), harness.DiskOpts{NVMe: i == 0}, "E18")

		defer os.Remove(v.disk)
	}

	for _, p := range []powerOff{
		{c, "s4", "shutdown.exe /h", false, vols},
		{c, "hybrid", "shutdown.exe /s /hybrid /t 0", true, vols},
	} {
		c.SetFastStartup(p.fastStartup)
		c.SetHibernation(true) // (with the volumes mounted)

		pids := p.keepBusy()

		time.Sleep(10 * time.Second) // (for the storms to blow)

		resumed := p.cycle()

		if resumed && p.tag == "s4" { // (a hybrid shutdown ended them)
			for _, pid := range pids {
				c.Guest.Kill(pid)
			}
		}

		for _, v := range vols {
			v.letter = waitExt4Volumes(c, c.DiskNumber(v.id), 1, p.what(v)+" after the resume")[1].Letter()
		}

		for _, v := range vols {
			p.expectLinuxChanges(v)
			p.expectReadOnly(v)
		}

		c.SetHibernation(false)
	}

	for _, v := range vols {
		dismountAndDetach(c, v.id, c.DiskNumber(v.id), v.letter)
		verifyAllClean(c, v.disk, "E18 "+v.id+" at the end", true)
	}
}

func (p powerOff) what(v *sleeper) string {
	return "E18 " + p.tag + ": " + v.id
}

// keepBusy leaves on each volume a directory and files that Windows has cached, some of them not written back yet, a
// deleted file that is open, and changes that go on during the transition. It returns the processes that do that.
func (p powerOff) keepBusy() (pids []int) {
	for _, v := range p.vols {
		p.MustRunPS(fmt.Sprintf(`$r = New-Object byte[] 8MB; (New-Object Random 5).NextBytes($r)
[IO.File]::WriteAllBytes('%[1]s:\old_%[2]s.bin', $r)
[IO.File]::WriteAllText('%[1]s:\kept_%[2]s.txt', 'just before')
[IO.Directory]::GetFileSystemEntries('%[1]s:\') | Out-Null`, v.letter, p.tag), 2*time.Minute)

		for _, args := range []string{fmt.Sprintf(`holdunlink %s:\unlinked_%s.bin`, v.letter, p.tag),
			fmt.Sprintf(`storm %s:\storm_%s %s %d 600`, v.letter, p.tag, p.Tool("e18_ack_"+v.id+".txt"), p.Seed+18)} {
			pids = append(pids, p.Spawn(p.Tool("e4test.exe")+" "+args, p.Tool(fmt.Sprintf("e18_out_%d.txt", len(pids)))))
		}
	}

	return pids
}

// cycle turns Windows off and on again; meanwhile another system changes the volumes, which must be clean then.
// It says whether Windows resumed; else it booted afresh.
func (p powerOff) cycle() (resumed bool) {
	boot := p.ReadBootTime()
	var offErr error
	_, err := p.VM.Hibernate(vm.Hibernation{Command: p.command,
		AtPowerOff: func() (err error) {
			defer recovered(&err)

			for _, v := range p.vols {
				verifyAllClean(p.Ctx, v.disk, p.what(v)+" at the power-off", true)
			}

			return nil
		},
		WhileOff: func() {
			defer recovered(&offErr)

			for _, v := range p.vols {
				linuxOn(p.Ctx, v.disk, p.tag)
			}
		}})

	p.Expect(err == nil, "%v", err)
	p.Expect(offErr == nil, "%v", offErr)

	resumed = p.ReadBootTime() == boot

	p.Logf("E18 %s: Windows resumed: %v", p.tag, resumed)
	p.Expect(resumed || p.tag == "hybrid", "E18 %s: Windows booted afresh instead of resuming", p.tag)

	return resumed
}

// expectLinuxChanges checks that Windows sees what linuxOn did, and not what it had cached.
func (p powerOff) expectLinuxChanges(v *sleeper) {
	got := p.MustRunPS(fmt.Sprintf(`"$(Test-Path '%[1]s:\old_%[2]s.bin') $((Get-Item '%[1]s:\from_%[2]s.txt').Length) " +
"$([IO.File]::ReadAllText('%[1]s:\linux_%[2]s\file.txt').StartsWith('linux %[2]s')) $([IO.File]::ReadAllText('%[1]s:\kept_%[2]s.txt'))"`,
		v.letter, p.tag), 2*time.Minute)

	want := fmt.Sprintf("False %d True just before", len("linux "+p.tag+"\n")*100000)

	p.Expect(strings.TrimSpace(got) == want, "%s: Windows doesn't see what is on the disk: got %q, want %q\n%s",
		p.what(v), report.Head(got, 200), want, report.Tail(ext4fs.ReadLog(p.Guest), 2000))
}

// expectReadOnly checks that a volume mounted while hibernation is on can't be written to; mounted again with it off, it
// can. The volume stays mounted like that.
func (p powerOff) expectReadOnly(v *sleeper) {
	try := func() string {
		return strings.TrimSpace(p.RunPS(fmt.Sprintf(`try { [IO.File]::WriteAllText('%s:\try.txt', 'x'); 'written' } catch { 'refused' }`, v.letter), 2*time.Minute).Stdout)
	}

	got := try()

	p.Expect(got == "refused", "%s: writing with hibernation on: %s", p.what(v), got)
	p.SetHibernation(false)
	p.RunPS(fmt.Sprintf("fsutil volume dismount %s:", v.letter), 2*time.Minute)

	got = try()

	p.Expect(got == "written", "%s: writing with hibernation off again: %s", p.what(v), got)
	p.SetHibernation(true) // (for the other volume)
	p.MustRunPS(fmt.Sprintf(`1..200 | %% { [IO.File]::WriteAllText("%[1]s:\after_%[2]s_$_.txt", "x" * 5000) }
Remove-Item -Recurse '%[1]s:\storm_%[2]s'`, v.letter, p.tag), 2*time.Minute)
}
