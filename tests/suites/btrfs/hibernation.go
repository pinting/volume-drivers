// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
)

func init() {
	register(harness.Test{
		ID:         "B34",
		Name:       "btrfs-hibernation",
		Run:        testHibernation,
		OnlyEnc:    "none",
		OnlyEncWhy: "WinLUKS closes its volumes before Windows hibernates (F12)",
		Reboots:    true,
		Title: "hibernation and fast startup: volumes are mounted read-only while either is on; ones mounted before are " +
			"dismounted first; what is changed on them meanwhile is what Windows sees, and isn't overwritten",
	})
}

// powerOff is a way to turn Windows off with its memory saved, with volumes mounted.
type powerOff struct {
	c           *harness.Ctx
	tag         string
	command     string
	fastStartup bool
	mustResume  bool            // not boot afresh
	labelled    *harness.Volume // Linux gives it a new label while Windows is off
	restored    *harness.Volume // it is an older copy of itself after that, whose generation is lower
}

func testHibernation(c *harness.Ctx) {
	c.RequireHibernation()

	labelled := c.NewVolume(harness.VolumeSpec{ID: "b34u", Size: 256 * mib})
	restored := c.NewVolume(harness.VolumeSpec{ID: "b34n", Size: 256 * mib, NVMe: true}) // (Windows may find USB disks anew)

	for _, p := range []*powerOff{
		{
			c:          c,
			tag:        "s4",
			command:    "shutdown.exe /h",
			mustResume: true,
			labelled:   labelled,
			restored:   restored,
		},
		{
			c:           c,
			tag:         "hybrid",
			command:     "shutdown.exe /s /hybrid /t 0",
			fastStartup: true,
			labelled:    labelled,
			restored:    restored,
		},
	} {
		p.check()
	}

	labelled.Finish()
	restored.Finish()
}

func (p *powerOff) check() {
	older := p.keepCopy()

	defer os.Remove(older)

	p.c.SetFastStartup(p.fastStartup)
	p.c.SetHibernation(true) // (with the volumes mounted)

	pids := p.keepBusy()

	time.Sleep(10 * time.Second) // (for the writers to be at work)

	resumed := p.turnOffAndOn(older)

	if resumed && p.mustResume { // (a hybrid shutdown ended them)
		for _, pid := range pids {
			p.c.Guest.Kill(pid)
		}
	}

	p.checkChanges()

	for _, v := range p.listVolumes() {
		p.checkReadOnly(v)
	}

	p.c.SetHibernation(false)
}

func (p *powerOff) listVolumes() []*harness.Volume {
	return []*harness.Volume{p.labelled, p.restored}
}

func (p *powerOff) render(v *harness.Volume, script string) string {
	return renderPS(script, v.Letter, "t", p.tag)
}

// keepCopy returns a copy of the volume that is restored later, with a file that Windows deletes afterwards.
func (p *powerOff) keepCopy() string {
	v := p.restored

	p.c.MustRunPS(p.render(v, `[IO.File]::WriteAllText('{{l}}:\older_{{t}}.txt', 'older')`), time.Minute)
	v.Eject()

	older := p.c.Path("b34_older.img")

	p.c.Must(os.Rename(v.ExtractImage(), older), "keeping a copy of %s", v.Spec.ID)
	v.Insert()
	p.c.MustRunPS(p.render(v, `Remove-Item '{{l}}:\older_{{t}}.txt'`), time.Minute)

	return older
}

const cachedBtrfsFilesScript = `
$r = New-Object byte[] 8MB
(New-Object Random 5).NextBytes($r)
[IO.File]::WriteAllBytes('{{l}}:\random_{{t}}.bin', $r)
[IO.File]::WriteAllText('{{l}}:\kept_{{t}}.txt', 'just before')
[IO.Directory]::GetFileSystemEntries('{{l}}:\') | Out-Null`

// keepBusy leaves on each volume files that Windows has cached, some of them not written yet, and a program that goes on
// writing during the transition. It returns the processes.
func (p *powerOff) keepBusy() []int {
	var pids []int

	for _, v := range p.listVolumes() {
		p.c.MustRunPS(p.render(v, cachedBtrfsFilesScript), 2*time.Minute)

		command := fmt.Sprintf("%s fsx %s %d 1000000 8388608 %s", p.c.Tool("fsx.exe"), v.Path("fsx_"+p.tag+".bin"),
			p.c.Seed, p.c.Tool("b34_model_"+v.Letter+".bin"))
		pids = append(pids, p.c.Spawn(command, p.c.Tool("b34_out_"+v.Letter+".txt")))
	}

	return pids
}

// turnOffAndOn turns Windows off and on again; meanwhile the volumes change. It says whether Windows resumed; else it
// booted afresh.
func (p *powerOff) turnOffAndOn(older string) bool {
	var changeErr error

	booted := p.c.ReadBootTime()
	_, err := p.c.VM.Hibernate(vm.Hibernation{
		Command: p.command,
		AtPowerOff: func() error {
			return catchFailure(func() {
				for _, v := range p.listVolumes() {
					v.HostCheck()
				}
			})
		},
		WhileOff: func() {
			changeErr = catchFailure(func() {
				p.changeLabel()
				p.putBack(p.restored, older)
			})
		},
	})

	p.c.Expect(err == nil, "%v", err)
	p.c.Expect(changeErr == nil, "%v", changeErr)

	resumed := p.c.ReadBootTime() == booted

	p.c.Logf("B34 %s: Windows resumed: %v", p.tag, resumed)
	p.c.Expect(resumed || !p.mustResume, "B34 %s: Windows booted afresh instead of resuming", p.tag)

	return resumed
}

// catchFailure turns a failed check into an error: the machine has to be started again first.
func catchFailure(check func()) (err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("%v", failure)
		}
	}()

	check()

	return nil
}

func (p *powerOff) changeLabel() {
	img := p.labelled.ExtractImage()

	defer os.Remove(img)

	_, err := hostexec.Must(nil, "btrfs", "filesystem", "label", img, "linux_"+p.tag)

	p.c.Must(err, "changing the label")
	p.putBack(p.labelled, img)
}

// putBack writes a file system over the volume's.
func (p *powerOff) putBack(v *harness.Volume, img string) {
	offset, size, err := image.FindMBRPartition(v.Image, 1, v.Spec.DiskSector)

	p.c.Must(err, "finding the partition of %s", v.Spec.ID)
	p.c.Must(image.CopyRegion(img, 0, v.Image, offset, size, false), "writing the file system of %s", v.Spec.ID)
}

// checkChanges checks that Windows sees what is on the disks, and not what it had cached.
func (p *powerOff) checkChanges() {
	for _, v := range p.listVolumes() {
		v.Rediscover()
		waitVolume(p.c, v.Letter)
	}

	got := strings.TrimSpace(p.c.MustRunPS(p.render(p.labelled, `
"$(([IO.DriveInfo]'{{l}}').VolumeLabel) $([IO.File]::ReadAllText('{{l}}:\kept_{{t}}.txt'))"`), 2*time.Minute))

	p.c.Expect(got == "linux_"+p.tag+" just before", "B34 %s: the label and the last file are %q", p.tag, got)

	got = strings.TrimSpace(p.c.MustRunPS(p.render(p.restored, `
"$(Test-Path '{{l}}:\kept_{{t}}.txt') $([IO.File]::ReadAllText('{{l}}:\older_{{t}}.txt'))"`), 2*time.Minute))

	p.c.Expect(got == "False older", "B34 %s: Windows doesn't see the older copy that is on the disk: %q", p.tag, got)
}

const writeFileScript = `try { [IO.File]::WriteAllText('{{l}}:\try.txt', 'x'); 'written' } catch { 'refused' }`

// checkReadOnly checks that a volume mounted while hibernation is on can't be written to; mounted again with it off, it
// can. The volume stays mounted like that.
func (p *powerOff) checkReadOnly(v *harness.Volume) {
	try := func() string {
		return strings.TrimSpace(p.c.RunPS(p.render(v, writeFileScript), 2*time.Minute).Stdout)
	}

	got := try()

	p.c.Expect(got == "refused", "B34 %s: writing to %s with hibernation on: %s", p.tag, v.Spec.ID, got)
	p.c.SetHibernation(false)

	code, out := p.c.Run(p.render(v, `fsutil volume dismount {{l}}: 2>&1 | Out-String`), 2*time.Minute)

	p.c.Expect(code == 0, "B34 %s: fsutil volume dismount: %s", p.tag, out)

	got = try()

	p.c.Expect(got == "written", "B34 %s: writing to %s with hibernation off again: %s", p.tag, v.Spec.ID, got)
	p.c.SetHibernation(true) // (for the other volume)
	p.c.MustRunPS(p.render(v, `1..200 | % { [IO.File]::WriteAllText("{{l}}:\after_{{t}}_$_.txt", "x" * 5000) }`), 2*time.Minute)
}
