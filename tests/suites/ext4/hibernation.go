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

// powerOff is a way of turning off Windows that saves its memory, while volumes are mounted.
type powerOff struct {
	c           *harness.Ctx
	tag         string
	command     string
	fastStartup bool
	mustResume  bool // it mustn't be a normal boot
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
	p.c.SetHibernation(true) // while the volumes are mounted

	pids := p.keepBusy()

	time.Sleep(10 * time.Second) // give the writers some time

	resumed := p.turnOffAndOn()

	if resumed && p.mustResume { // a hybrid shutdown has ended them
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

// render does the same as testDisk.render, and also replaces {{t}} with the tag.
func (p *powerOff) render(d *testDisk, script string) string {
	return harness.RenderPS(script, map[string]string{"l": d.letter, "t": p.tag})
}

const cachedFilesScript = `
$r = New-Object byte[] 8MB
(New-Object Random 5).NextBytes($r)
[IO.File]::WriteAllBytes('{{l}}:\old_{{t}}.bin', $r)
[IO.File]::WriteAllText('{{l}}:\kept_{{t}}.txt', 'just before')
[IO.Directory]::GetFileSystemEntries('{{l}}:\') | Out-Null`

// keepBusy prepares each volume with a directory and files that Windows has cached, some of them
// not written yet, a deleted file that's still open, and changes that carry on during the
// transition. It returns the PIDs of the programs doing this.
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

// turnOffAndOn turns Windows off and on again. In between, another system changes the volumes,
// which have to be clean at that point. It returns whether Windows resumed rather than booting
// normally.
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

// catch returns a failed check as an error, as the VM has to be started again first.
func catch(check func()) (err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("%v", failure)
		}
	}()

	check()

	return nil
}

// changeOnLinux changes the filesystem on an unplugged disk like another system would. This
// includes freeing and allocating blocks, inodes and directory entries, so that they're different
// from what Windows knew.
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

// getLinuxText returns the contents of the files created by changeOnLinux.
func (p *powerOff) getLinuxText() string {
	return strings.Repeat("linux "+p.tag+"\n", 100000)
}

// checkLinuxChanges checks that Windows sees the changes made by changeOnLinux rather than what it
// had cached.
func (p *powerOff) checkLinuxChanges(d *testDisk) {
	got := p.c.MustRunPS(p.render(d, `
"$(Test-Path '{{l}}:\old_{{t}}.bin') $((Get-Item '{{l}}:\from_{{t}}.txt').Length) " +
"$([IO.File]::ReadAllText('{{l}}:\linux_{{t}}\file.txt').StartsWith('linux {{t}}')) " +
[IO.File]::ReadAllText('{{l}}:\kept_{{t}}.txt')`), 2*time.Minute)

	want := fmt.Sprintf("False %d True just before", len(p.getLinuxText()))

	p.c.Expect(strings.TrimSpace(got) == want, "%s: Windows doesn't see what is on the disk: got %q, want %q\n%s",
		p.describe(d), report.Head(got, 200), want, report.Tail(ext4fs.ReadLog(p.c.Guest), 2000))
}

// checkReadOnly checks that a volume is read-only if it was mounted while hibernation is enabled,
// and that it's writable after mounting it again with hibernation disabled. The volume stays
// mounted.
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
	p.c.SetHibernation(true) // for the other volume
	p.c.MustRunPS(p.render(d, `1..200 | % { [IO.File]::WriteAllText("{{l}}:\after_{{t}}_$_.txt", "x" * 5000) }
Remove-Item -Recurse '{{l}}:\storm_{{t}}'`), 2*time.Minute)
}
