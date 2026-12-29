// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	harness.Register(harness.Test{
		ID:         "F12",
		Name:       "hibernation",
		Run:        testHibernation,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests WinLUKS hibernation/fast-startup key-wipe fail-safes",
		Reboots:    true,
		Title:      "hibernation fail-safes: refuse opens while hibernation or fast startup is on; flush/dismount/wipe keys before S4/hybrid shutdown; resume and reopen intact",
	})
}

var (
	volStateRE = regexp.MustCompile(`volume \d+: (\w+)`)
	driveRE    = regexp.MustCompile(`drive:\s+(\S)`)
)

// volumeStates returns the state of each volume by drive letter from the output of "winluks
// status".
func volumeStates(st string) map[string]string {
	res := map[string]string{}
	state := ""

	for _, l := range strings.Split(st, "\n") {
		l = strings.TrimSpace(l)

		if m := volStateRE.FindStringSubmatch(l); m != nil {
			state = m[1]
		}

		if m := driveRE.FindStringSubmatch(l); m != nil && state != "" {
			res[m[1]] = state
			state = ""
		}
	}

	return res
}

// hibernator tests all ways of putting Windows to sleep, with one container on an internal disk and
// one on a USB disk.
type hibernator struct {
	c       *harness.Ctx
	volumes []*harness.Volume
	keys    map[string][]byte // volume key for each disk
	tree    image.Tree        // copied to the volumes before each transition
	want    image.Tree        // what should be on the volumes at this point
	dump    string            // dump of the guest's memory
}

func testHibernation(c *harness.Ctx) {
	hasSleep := c.RequireHibernation()

	if !hasSleep {
		// The VM only has Windows' Basic Display Adapter, which disables S3.
		c.Logf("S3 isn't available in this VM (Windows: disabled by the display driver); testing hibernation only")
	}

	h := newHibernator(c)

	h.checkRefusals()
	h.checkControl()
	h.checkHibernation()
	h.checkHybridShutdown()
	h.checkShutdown()

	if hasSleep {
		h.checkSleep()
	}

	for _, v := range h.volumes {
		v.Eject()
		v.LastVerify(h.want, "fsx_")
	}
}

// newHibernator creates an internal (NVMe) and a USB disk, both of which are formatted by Windows.
func newHibernator(c *harness.Ctx) *hibernator {
	h := &hibernator{
		c:    c,
		keys: map[string][]byte{},
		tree: c.PushTree(),
		want: image.Tree{},
		dump: c.Path("f12_ram.elf"),
	}

	c.SetFastStartup(false)
	c.SetHibernation(false)

	h.volumes = []*harness.Volume{
		c.NewVolume(harness.VolumeSpec{ID: "f12n", Size: 256 * MiB, NVMe: canUseNVMe(c)}),
		c.NewVolume(harness.VolumeSpec{ID: "f12u", Size: 160 * MiB, Format: luks.LUKS1("aes-xts-plain64", 512, "sha256")}),
	}

	for _, v := range h.volumes {
		key, err := luks.DumpVolumeKey(v.Image, []byte(passphrase), "")

		c.Must(err, "reading the volume key of %s", v.Spec.ID)

		h.keys[v.Spec.ID] = key
	}

	return h
}

func (h *hibernator) findKeys() (map[string][]luks.KeyFind, []string) {
	var found map[string][]luks.KeyFind
	var context []string

	err := h.c.VM.ScanRAM(h.dump, func(memory io.Reader) error {
		var err error

		found, context, err = luks.FindKeys(memory, h.keys)

		return err
	})

	h.c.Must(err, "searching the guest's memory")

	return found, context
}

func listNames(m map[string][]luks.KeyFind) []string {
	return slices.Sorted(maps.Keys(m))
}

// mountAll opens the volumes after disabling hibernation.
func (h *hibernator) mountAll() {
	h.c.SetHibernation(false)

	for _, v := range h.volumes {
		v.Mount()
	}
}

// startWriters writes files just before a transition without flushing them, and starts fsx on each
// volume, which keeps running during the transition. Closing the volumes has to flush the files and
// make fsx fail.
func (h *hibernator) startWriters(tag string) []int {
	c := h.c
	text := "written just before " + tag
	var pids []int

	for _, v := range h.volumes {
		c.CopyTree(v.Letter, tag)
		c.MustRunPS(fmt.Sprintf("[IO.File]::WriteAllText('%s', '%s')", v.Path(tag+".txt"), text), 0)

		out := c.Tool(fmt.Sprintf("f12_%s_out.txt", v.Letter))

		c.Remove(out)

		pids = append(pids, c.Spawn(fmt.Sprintf("%s %s %d 1000000 8388608 %s", getFsxCommand(c), v.Path("fsx_"+tag+".bin"), c.Seed,
			c.Tool(fmt.Sprintf("f12_%s_model.bin", v.Letter))), out))
	}

	time.Sleep(15 * time.Second)

	for _, p := range pids {
		c.Expect(c.Guest.Alive(p), "fsx ended before the power transition")
	}

	h.want = image.MergeTrees(h.want, h.tree.AddPrefix(tag), image.Files{tag + ".txt": []byte(text)}.Hash())

	return pids
}

// checkOff returns a function that's called when the VM powers off. It checks that there are no
// keys in memory, and that the filesystems on the disks are complete and clean.
func (h *hibernator) checkOff(when string) func() error {
	return func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("%v", r)
			}
		}()

		c := h.c
		found, ctx := h.findKeys()

		if len(found) > 0 {
			return fmt.Errorf("volume keys are still in memory at the power-off after %s: %v\n%s", when,
				listNames(found), strings.Join(ctx, "\n"))
		}

		c.Logf("%s: no volume key in memory at the power-off", when)

		for _, v := range h.volumes {
			v.HostVerify(h.want, "fsx_")
		}

		c.Logf("%s: the file systems are clean and complete on the disks while the machine is off", when)

		return nil
	}
}

func (h *hibernator) reopen() {
	c := h.c

	h.mountAll()

	for _, v := range h.volumes {
		checkTree(c, v.Path(""), h.want, v.Letter+": after reopening", "fsx_")
		c.ExpectChkdsk(v.Letter)
	}
}

// checkRefusals checks that volumes can't be opened while hibernation is enabled, both with fast
// startup (Windows' default) and without it. winluks.exe should refuse this before asking for the
// passphrase, and so should the driver itself.
func (h *hibernator) checkRefusals() {
	c := h.c

	for _, v := range h.volumes {
		v.Unmount()
	}

	c.SetHibernation(true)

	open := fmt.Sprintf("open %s --letter %s", h.volumes[0].Device(), h.volumes[0].Letter)

	for _, fast := range []bool{true, false} {
		c.SetFastStartup(fast)

		code, out := c.Winluks(open, vm.WinluksOpts{Passphrase: harness.Pass(passphrase)})

		c.Expect(code == 5 && strings.Contains(out, "hibernation is on") && !strings.Contains(out, "Enter passphrase"),
			"open with hibernation on (fast startup %v): exit code %d, expected 5 and the reason:\n%s", fast, code, out)

		code, out = c.Winluks(open, vm.WinluksOpts{
			Passphrase: harness.Pass(passphrase),
			Env:        map[string]string{"WINLUKS_TEST_SKIP_POWER_CHECK": "1"},
		})

		c.Expect(code == 5 && strings.Contains(out, "hibernation is on"),
			"the driver opened a container with hibernation on (fast startup %v): exit code %d:\n%s", fast, code, out)

		c.ExpectNoneOpen("a volume is open after the refusals")
	}

	found, context := h.findKeys()

	c.Expect(len(found) == 0,
		"the volume key of the refused open is still in memory: %v\n%s", listNames(found), strings.Join(context, "\n"))
}

// checkControl checks that volumes can be opened while hibernation is disabled. It also checks that
// our search finds the keys of open volumes, as otherwise it would prove nothing.
func (h *hibernator) checkControl() {
	c := h.c

	h.mountAll()

	found, _ := h.findKeys()

	c.Expect(len(found) == len(h.keys),
		"the memory search doesn't find the keys of the open volumes (%v): it would prove nothing", listNames(found))

	c.Logf("volume keys found in memory while open: %v", listNames(found))
}

// checkResumed checks Windows after a hibernation that was started with the volumes open and the
// processes in pids using them.
func (h *hibernator) checkResumed(when, tBoot string, pids []int) {
	c := h.c

	c.Expect(c.ReadBootTime() == tBoot, "Windows booted afresh instead of resuming after %s", when)

	st := c.ReadStatus()

	c.Expect(strings.Contains(st, "no containers are open"), "volumes are open after %s:\n%s", when, st)
	c.Expect(strings.Contains(st, "closed before Windows went to sleep or hibernated"),
		"status doesn't say why the volumes closed:\n%s", st)

	_, logText := c.Winluks("log", vm.WinluksOpts{Timeout: 2 * time.Minute})

	c.Expect(strings.Contains(logText, "may write the hibernation file: closing 2 volume(s)"),
		"driver log:\n%s", logText)

	for _, p := range pids {
		c.Guest.Kill(p)
	}
}

// checkHibernation tests hibernation (S4) under load, after enabling it while the volumes are open.
func (h *hibernator) checkHibernation() {
	c := h.c

	c.SetHibernation(true)

	tBoot := c.ReadBootTime()
	pids := h.startWriters("s4")
	_, err := c.VM.Hibernate(vm.Hibernation{AtPowerOff: h.checkOff("hibernation")})

	c.Expect(err == nil, "%v", err)
	h.checkResumed("hibernation", tBoot, pids)
	h.reopen()
	c.Logf("S4: volumes closed before the hibernation file was written, data complete, Windows resumed, reopened intact")
}

// checkHybridShutdown enables hibernation and fast startup while volumes are open. Shutting down is
// then a hybrid shutdown, which hibernates the kernel, and has to close the volumes in the same
// way.
func (h *hibernator) checkHybridShutdown() {
	c := h.c

	c.SetHibernation(true)
	c.SetFastStartup(true)

	pids := h.startWriters("hybrid")
	_, err := c.VM.Hibernate(vm.Hibernation{Command: "shutdown.exe /s /hybrid /t 0", AtPowerOff: h.checkOff("a hybrid shutdown")})

	c.Expect(err == nil, "%v", err)

	// Kernel-Boot event 27 contains the boot type, which is 0 for a cold boot and 1 for a hybrid boot
	// (fast startup). Windows only decides whether to resume the kernel when booting. We've already
	// checked at the power-off that the volumes were closed.
	out := c.RunPS("$e = Get-WinEvent -FilterHashtable @{LogName='System'; ProviderName='Microsoft-Windows-Kernel-Boot'; Id=27} "+
		"-MaxEvents 1; \"BOOTTYPE=$($e.Properties[0].Value)\"", 0).Stdout

	hybrid := strings.Contains(out, "BOOTTYPE=1")

	c.Logf("start after the hybrid shutdown: hybrid boot %v (%s)", hybrid, strings.TrimSpace(out))
	c.ExpectNoneOpen("volumes are open after the hybrid shutdown")

	if hybrid {
		_, logText := c.Winluks("log", vm.WinluksOpts{Timeout: 2 * time.Minute})

		c.Expect(strings.Count(logText, "may write the hibernation file: closing 2 volume(s)") >= 2,
			"the driver log doesn't show the volumes closed for the hybrid shutdown:\n%s", logText)
	}

	for _, p := range pids {
		c.Guest.Kill(p)
	}

	c.SetFastStartup(false)

	for _, v := range h.volumes {
		v.Rediscover()
	}

	h.reopen()
	c.Logf("hybrid shutdown: volumes closed first, data complete, reopened intact")
}

// checkShutdown does the opposite. With hibernation disabled nothing can get written to a
// hibernation file, so the driver leaves the volumes open and their keys are still in memory at the
// power-off. This proves that they're missing after a hibernation because the volumes were closed.
func (h *hibernator) checkShutdown() {
	c := h.c

	c.SetHibernation(false)

	_, err := c.VM.Hibernate(vm.Hibernation{Command: "shutdown.exe /s /t 0", AtPowerOff: func() error {
		found, _ := h.findKeys()

		if len(found) != len(h.keys) {
			return fmt.Errorf("after an ordinary shutdown with open volumes the keys aren't in memory (%v): the power-off checks would prove nothing",
				listNames(found))
		}

		c.Logf("control: hibernation off, ordinary shutdown with open volumes: both keys are in memory at the power-off")

		return nil
	}})

	c.Expect(err == nil, "%v", err)
	c.ExpectNoneOpen("volumes are open after a restart")

	for _, v := range h.volumes {
		v.Rediscover()
	}

	h.reopen()
	c.Logf("ordinary shutdown with open volumes: flushed, reopened intact")
}

// checkSleep tests sleep (S3) if the machine supports it. With hibernation enabled the volumes get
// closed, as hybrid sleep writes the hibernation file. Otherwise they stay open.
func (h *hibernator) checkSleep() {
	c := h.c

	c.SetHibernation(true)
	c.Must(c.VM.Suspend(20*time.Second), "sleeping")
	c.ExpectNoneOpen("volumes stayed open over a sleep with hibernation on")
	h.reopen()
	c.Must(c.VM.Suspend(20*time.Second), "sleeping")

	st := volumeStates(c.ReadStatus())

	for _, v := range h.volumes {
		c.Expect(st[v.Letter] == "active", "volumes closed over a sleep with hibernation off: %v", st)
	}

	c.Logf("S3: volumes closed with hibernation on, kept with it off")
}
