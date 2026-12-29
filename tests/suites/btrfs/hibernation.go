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

// powerOff is a way of turning off Windows that saves its memory, while volumes are mounted.
type powerOff struct {
	c           *harness.Ctx
	tag         string
	command     string
	fastStartup bool
	mustResume  bool            // it mustn't be a normal boot
	labelled    *harness.Volume // volume whose label is changed by Linux while Windows is off
	restored    *harness.Volume // volume which is replaced by an older copy of itself with a lower generation
}

func testHibernation(c *harness.Ctx) {
	c.RequireHibernation()

	labelled := c.NewVolume(harness.VolumeSpec{ID: "b34u", Size: 256 * mib})
	restored := c.NewVolume(harness.VolumeSpec{ID: "b34n", Size: 256 * mib, NVMe: true}) // Windows might detect USB disks again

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
	p.c.SetHibernation(true) // while the volumes are mounted

	pids := p.keepBusy()

	time.Sleep(10 * time.Second) // give the writers some time

	resumed := p.turnOffAndOn(older)

	if resumed && p.mustResume { // a hybrid shutdown has ended them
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

// keepCopy returns a copy of the volume, which gets restored later. It contains a file that Windows
// deletes afterwards.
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

// keepBusy creates files on each volume, so that Windows has them in its cache with some of them
// not written yet, and starts a program that carries on writing during the transition. It returns
// the PIDs.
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

// turnOffAndOn turns Windows off and on again, and changes the volumes in between. It returns
// whether Windows resumed rather than booting normally.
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

// catchFailure returns a failed check as an error, as the VM has to be started again first.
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

// putBack overwrites the volume's filesystem with the one in img.
func (p *powerOff) putBack(v *harness.Volume, img string) {
	offset, size, err := image.FindMBRPartition(v.Image, 1, v.Spec.DiskSector)

	p.c.Must(err, "finding the partition of %s", v.Spec.ID)
	p.c.Must(image.CopyRegion(img, 0, v.Image, offset, size, false), "writing the file system of %s", v.Spec.ID)
}

// checkChanges checks that Windows sees what's on the disks rather than what it had cached.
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

// checkReadOnly checks that a volume is read-only if it was mounted while hibernation is enabled,
// and that it's writable after mounting it again with hibernation disabled. The volume stays
// mounted.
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
	p.c.SetHibernation(true) // for the other volume
	p.c.MustRunPS(p.render(v, `1..200 | % { [IO.File]::WriteAllText("{{l}}:\after_{{t}}_$_.txt", "x" * 5000) }`), 2*time.Minute)
}
