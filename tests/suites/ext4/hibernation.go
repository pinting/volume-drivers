// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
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

// powerOff is a way to turn Windows off with its memory saved, with volumes mounted.
type powerOff struct {
	c           *harness.Ctx
	tag         string
	command     string
	fastStartup bool
	mustResume  bool // not boot afresh
	disks       []*testDisk
}

func testHibernation(c *harness.Ctx) {
	c.RequireHibernation()

	disks := []*testDisk{
		attachDisk(c, "e18n", "E18 internal disk", makePartition(c, "e18n", "", 256), harness.DiskOpts{NVMe: true}),
		attachDisk(c, "e18u", "E18 USB disk", makePartition(c, "e18u", "", 256), harness.DiskOpts{}),
	}

	for _, p := range []*powerOff{
		{
			c:          c,
			tag:        "s4",
			command:    "shutdown.exe /h",
			mustResume: true,
			disks:      disks,
		},
		{
			c:           c,
			tag:         "hybrid",
			command:     "shutdown.exe /s /hybrid /t 0",
			fastStartup: true,
			disks:       disks,
		},
	} {
		p.check()
	}

	for _, d := range disks {
		d.dismount()
		d.finishClean()
	}
}

func (p *powerOff) check() {
	p.c.SetFastStartup(p.fastStartup)
	p.c.SetHibernation(true) // (with the volumes mounted)

	pids := p.keepBusy()

	time.Sleep(10 * time.Second) // (for the storms to blow)

	resumed := p.turnOffAndOn()

	if resumed && p.mustResume { // (a hybrid shutdown ended them)
		for _, pid := range pids {
			p.c.Guest.Kill(pid)
		}
	}

	for _, d := range p.disks {
		d.find("after the resume")
	}

	for _, d := range p.disks {
		p.checkLinuxChanges(d)
		p.checkReadOnly(d)
	}

	p.c.SetHibernation(false)
}

func (p *powerOff) describe(d *testDisk) string {
	return p.tag + ": " + d.what
}

// render is testDisk.render, with {{t}} for the tag.
func (p *powerOff) render(d *testDisk, script string) string {
	return harness.RenderPS(script, map[string]string{"l": d.letter, "t": p.tag})
}

const cachedFilesScript = `
$r = New-Object byte[] 8MB
(New-Object Random 5).NextBytes($r)
[IO.File]::WriteAllBytes('{{l}}:\old_{{t}}.bin', $r)
[IO.File]::WriteAllText('{{l}}:\kept_{{t}}.txt', 'just before')
[IO.Directory]::GetFileSystemEntries('{{l}}:\') | Out-Null`

// keepBusy leaves on each volume a directory and files that Windows has cached, some of them not written back yet, a
// deleted file that is open, and changes that go on during the transition. It returns the processes that do that.
func (p *powerOff) keepBusy() []int {
	var pids []int

	for _, d := range p.disks {
		p.c.MustRunPS(p.render(d, cachedFilesScript), 2*time.Minute)

		storm := fmt.Sprintf(`storm {{l}}:\storm_{{t}} %s %d 600`, p.c.Tool("e18_ack_"+d.id+".txt"), p.c.Seed+18)

		for _, args := range []string{`holdunlink {{l}}:\unlinked_{{t}}.bin`, storm} {
			output := p.c.Tool(fmt.Sprintf("e18_out_%d.txt", len(pids)))
			pids = append(pids, p.c.Spawn(p.c.Tool("e4test.exe")+" "+p.render(d, args), output))
		}
	}

	return pids
}

// turnOffAndOn turns Windows off and on again; meanwhile another system changes the volumes, which must be clean then.
// It says whether Windows resumed; else it booted afresh.
func (p *powerOff) turnOffAndOn() bool {
	var changeErr error

	booted := p.c.ReadBootTime()
	_, err := p.c.VM.Hibernate(vm.Hibernation{
		Command: p.command,
		AtPowerOff: func() error {
			return catch(func() {
				for _, d := range p.disks {
					checkDisk(p.c, d.path, p.describe(d)+" at the power-off", true)
				}
			})
		},
		WhileOff: func() {
			changeErr = catch(func() {
				for _, d := range p.disks {
					p.changeOnLinux(d.path)
				}
			})
		},
	})

	p.c.Expect(err == nil, "%v", err)
	p.c.Expect(changeErr == nil, "%v", changeErr)

	resumed := p.c.ReadBootTime() == booted

	p.c.Logf("E18 %s: Windows resumed: %v", p.tag, resumed)
	p.c.Expect(resumed || !p.mustResume, "E18 %s: Windows booted afresh instead of resuming", p.tag)

	return resumed
}

// catch turns a failed check into an error: the machine has to be started again first.
func catch(check func()) (err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("%v", failure)
		}
	}()

	check()

	return nil
}

// changeOnLinux changes the file system on an unplugged disk the way another system would: with
// blocks, inodes and directory entries freed and taken that Windows knew otherwise.
func (p *powerOff) changeOnLinux(disk string) {
	part := disk + "?offset=1048576"
	text := p.c.Path("e18_" + p.tag + ".txt")
	script := p.c.Path("e18_" + p.tag + ".debugfs")
	commands := strings.NewReplacer("TAG", p.tag, "TEXT", text).Replace(`rm /old_TAG.bin
write TEXT from_TAG.txt
mkdir /linux_TAG
cd /linux_TAG
write TEXT file.txt
`)

	p.c.Must(os.WriteFile(text, []byte(p.getLinuxText()), 0o644), "writing %s", text)
	p.c.Must(os.WriteFile(script, []byte(commands), 0o644), "writing %s", script)

	result, err := hostexec.Must(nil, "debugfs", "-w", "-f", script, part)

	p.c.Must(err, "debugfs on %s", part)
	p.c.Logf("E18 changed on the host:\n%s", report.Tail(result.Output(), 1000))
	checkClean(p.c, part, "after the changes made on the host")
	os.Remove(text)
	os.Remove(script)
}

// getLinuxText returns the content of the files that changeOnLinux makes.
func (p *powerOff) getLinuxText() string {
	return strings.Repeat("linux "+p.tag+"\n", 100000)
}

// checkLinuxChanges checks that Windows sees what changeOnLinux did, and not what it had cached.
func (p *powerOff) checkLinuxChanges(d *testDisk) {
	got := p.c.MustRunPS(p.render(d, `
"$(Test-Path '{{l}}:\old_{{t}}.bin') $((Get-Item '{{l}}:\from_{{t}}.txt').Length) " +
"$([IO.File]::ReadAllText('{{l}}:\linux_{{t}}\file.txt').StartsWith('linux {{t}}')) " +
[IO.File]::ReadAllText('{{l}}:\kept_{{t}}.txt')`), 2*time.Minute)

	want := fmt.Sprintf("False %d True just before", len(p.getLinuxText()))

	p.c.Expect(strings.TrimSpace(got) == want, "%s: Windows doesn't see what is on the disk: got %q, want %q\n%s",
		p.describe(d), report.Head(got, 200), want, report.Tail(ext4fs.ReadLog(p.c.Guest), 2000))
}

// checkReadOnly checks that a volume mounted while hibernation is on can't be written to; mounted again with it off, it
// can. The volume stays mounted like that.
func (p *powerOff) checkReadOnly(d *testDisk) {
	try := func() string {
		return strings.TrimSpace(d.runPS(`try { [IO.File]::WriteAllText('{{l}}:\try.txt', 'x'); 'written' } catch { 'refused' }`, 2*time.Minute))
	}

	got := try()

	p.c.Expect(got == "refused", "%s: writing with hibernation on: %s", p.describe(d), got)
	p.c.SetHibernation(false)

	rc, out := p.c.Run(d.render(`fsutil volume dismount {{l}}: 2>&1 | Out-String`), 2*time.Minute)

	p.c.Expect(rc == 0, "%s: fsutil volume dismount: %s", p.describe(d), out)

	got = try()

	p.c.Expect(got == "written", "%s: writing with hibernation off again: %s", p.describe(d), got)
	p.c.SetHibernation(true) // (for the other volume)
	p.c.MustRunPS(p.render(d, `1..200 | % { [IO.File]::WriteAllText("{{l}}:\after_{{t}}_$_.txt", "x" * 5000) }
Remove-Item -Recurse '{{l}}:\storm_{{t}}'`), 2*time.Minute)
}
