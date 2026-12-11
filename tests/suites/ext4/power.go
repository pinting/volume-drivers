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

const powerKey = `HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Power`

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
	out, err := exec.Command("e2fsck", "-fn", part).CombinedOutput()
	c.Must(err, "e2fsck after the changes made on the host: %s", out)
}

// recovered turns a failed check into an error: the machine has to be started again first.
func recovered(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("%v", r)
	}
}

func testHibernation(c *harness.Ctx) {
	before := strings.TrimSpace(c.PS(fmt.Sprintf("(Get-ItemProperty -LiteralPath '%s').HiberbootEnabled", powerKey), 0).Stdout)
	hibernation := func(v string) { c.MustPS("powercfg /hibernate "+v, 5*time.Minute) }
	out := c.PS("powercfg /hibernate on 2>&1 | Out-String; powercfg /a 2>&1 | Out-String -Width 200", 5*time.Minute).Stdout
	c.Expect(strings.Contains(strings.SplitN(out, "not available", 2)[0], "Hibernate"), "the VM offers no hibernation:\n%s", out)
	hiberboot := func(v string) {
		c.MustPS(fmt.Sprintf("Set-ItemProperty -LiteralPath '%s' -Name HiberbootEnabled -Type DWord -Value %s", powerKey, v), 2*time.Minute)
	}
	c.Defer(func() {
		c.PS("powercfg /hibernate off", 5*time.Minute)
		if before != "" {
			hiberboot(before)
		}
	})
	dumps := c.Bugchecks()
	hibernation("off")

	// an internal disk and a USB one
	type volume struct{ id, disk, letter string }
	vols := []*volume{{id: "e18n"}, {id: "e18u"}}
	for i, v := range vols {
		v.disk, _, v.letter = attachSingleExt4(c, v.id, mkfsExt4(c, v.id, "", 256), harness.DiskOpts{NVMe: i == 0}, "E18")
		defer os.Remove(v.disk)
	}
	find := func(when string) {
		for _, v := range vols {
			v.letter = waitExt4Volumes(c, c.DiskNumber(v.id), 1, when)[1].Letter()
		}
	}
	bootTime := func() string {
		return strings.TrimSpace(c.PS("(Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToString('o')", 0).Stdout)
	}

	for _, kind := range []struct{ tag, command, hiberboot string }{
		{"s4", "shutdown.exe /h", "0"},
		{"hybrid", "shutdown.exe /s /hybrid /t 0", "1"},
	} {
		what := "E18 " + kind.tag
		hiberboot(kind.hiberboot)
		hibernation("on") // (with the volumes mounted)
		var pids []int
		for _, v := range vols {
			// a directory and files that Windows has cached, some of them not written back yet,
			// a deleted file that is open, and changes going on during the transition
			c.MustPS(fmt.Sprintf(`$r = New-Object byte[] 8MB; (New-Object Random 5).NextBytes($r)
[IO.File]::WriteAllBytes('%[1]s:\old_%[2]s.bin', $r)
[IO.File]::WriteAllText('%[1]s:\kept_%[2]s.txt', 'just before')
[IO.Directory]::GetFileSystemEntries('%[1]s:\') | Out-Null`, v.letter, kind.tag), 2*time.Minute)
			for _, args := range []string{fmt.Sprintf(`holdunlink %s:\unlinked_%s.bin`, v.letter, kind.tag),
				fmt.Sprintf(`storm %s:\storm_%s %s %d 600`, v.letter, kind.tag, c.Tool("e18_ack_"+v.id+".txt"), c.Seed+18)} {
				pids = append(pids, c.Spawn(c.Tool("e4test.exe")+" "+args, c.Tool(fmt.Sprintf("e18_out_%d.txt", len(pids)))))
			}
		}
		time.Sleep(10 * time.Second)
		tBoot := bootTime()

		var offErr error
		_, err := c.VM.Hibernate(vm.Hibernation{Command: kind.command,
			AtPowerOff: func() (err error) {
				defer recovered(&err)
				for _, v := range vols {
					verifyAllClean(c, v.disk, what+": "+v.id+" at the power-off", true)
				}
				return nil
			},
			WhileOff: func() {
				defer recovered(&offErr)
				for _, v := range vols {
					linuxOn(c, v.disk, kind.tag)
				}
			}})
		c.Expect(err == nil, "%v", err)
		c.Expect(offErr == nil, "%v", offErr)
		resumed := bootTime() == tBoot
		c.Logf("%s: Windows resumed: %v", what, resumed)
		c.Expect(resumed || kind.tag == "hybrid", "%s: Windows booted afresh instead of resuming", what)
		if resumed && kind.tag == "s4" { // (a hybrid shutdown ended them)
			for _, p := range pids {
				c.G.Kill(p)
			}
		}

		find(what + ": after the resume")
		for _, v := range vols {
			got := c.MustPS(fmt.Sprintf(`"$(Test-Path '%[1]s:\old_%[2]s.bin') $((Get-Item '%[1]s:\from_%[2]s.txt').Length) " +
"$([IO.File]::ReadAllText('%[1]s:\linux_%[2]s\file.txt').StartsWith('linux %[2]s')) $([IO.File]::ReadAllText('%[1]s:\kept_%[2]s.txt'))"`,
				v.letter, kind.tag), 2*time.Minute)
			want := fmt.Sprintf("False %d True just before", len("linux "+kind.tag+"\n")*100000)
			c.Expect(strings.TrimSpace(got) == want, "%s: %s: Windows doesn't see what is on the disk: got %q, want %q\n%s",
				what, v.id, report.Head(got, 200), want, report.Tail(ext4fs.ReadLog(c.G), 2000))
			// hibernation is on still, so it was mounted read-only; off, and mounted again: not any more
			try := func() string {
				return strings.TrimSpace(c.PS(fmt.Sprintf(`try { [IO.File]::WriteAllText('%s:\try.txt', 'x'); 'written' } catch { 'refused' }`, v.letter), 2*time.Minute).Stdout)
			}
			got = try()
			c.Expect(got == "refused", "%s: %s: writing with hibernation on: %s", what, v.id, got)
			hibernation("off")
			c.PS(fmt.Sprintf("fsutil volume dismount %s:", v.letter), 2*time.Minute)
			got = try()
			c.Expect(got == "written", "%s: %s: writing with hibernation off again: %s", what, v.id, got)
			hibernation("on") // (for the other volume; this one stays mounted)
			c.MustPS(fmt.Sprintf(`1..200 | %% { [IO.File]::WriteAllText("%[1]s:\after_%[2]s_$_.txt", "x" * 5000) }
Remove-Item -Recurse '%[1]s:\storm_%[2]s'`, v.letter, kind.tag), 2*time.Minute)
		}
		hibernation("off")
		c.ExpectNoNewBugchecks(dumps)
	}

	for _, v := range vols {
		dismountAndDetach(c, v.id, c.DiskNumber(v.id), v.letter)
		verifyAllClean(c, v.disk, "E18 "+v.id+" at the end", true)
	}
}
