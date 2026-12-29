// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	harness.Register(harness.Test{
		ID:           "F21",
		Name:         "lowres-meta",
		Run:          testLowresMeta,
		OnlyEnc:      "luks",
		OnlyEncWhy:   "tests WinLUKS under Driver Verifier low-resources simulation",
		LowResources: true,
		Title:        "low-resources simulation, metadata: renames, moves, deletes, hard links, streams, truncation, sparse ranges and directories while allocations fail at random; failures allowed, crashes/leaks/garbage/corruption forbidden",
	})

	harness.Register(harness.Test{
		ID:           "F24",
		Name:         "lowres-meta-plain",
		Run:          testLowresMetaPlain,
		OnlyEnc:      "none",
		OnlyEncWhy:   "F21 does this inside WinLUKS; here the file system's driver is alone under the simulation",
		OwnDriver:    true,
		LowResources: true,
		Title:        "low-resources simulation, metadata, on a plain disk: F21's rounds with the file system's driver alone under the simulation, mounted and dismounted between rounds",
	})
}

// lowresMetaScript does one round. The files that it creates can be checked on their own, regardless of what has failed
// while they were being created or changed:
//   - o<k>.ok and its hard links h<k>.ok are written completely as a .tmp, flushed, and then renamed. The first 32 bytes
//     are the SHA-256 of the rest. If this is wrong, the file was either renamed before all of its data had been written,
//     or it contains the data of another file.
//   - t<k>.bin and the stream "s" of the .ok files are randomly written, truncated, extended and zeroed. Byte i is either
//     the pattern's byte for i, which is never 0, or 0 for a hole, an extension or a zeroed range. Anything else is stale
//     data or that of another file.
//
// Each round checks all files after the volume has been mounted, then changes them, and checks them again.
//
//go:embed lowres_meta.ps1
var lowresMetaScript string

var (
	metaBadRE     = regexp.MustCompile(`(?m)^BAD .*$`)
	metaFailRE    = regexp.MustCompile(`(?m)^OPFAIL: ([^:]*): (.*)$`)
	metaCheckedRE = regexp.MustCompile(`CHECKED \((mounted|changed)\): (\d+)`)
)

func testLowresMeta(c *harness.Ctx) {
	c.WaitFaults()

	l := newLowresContainer(c, "lowresmeta", c.CreateFSContainer("lowresmeta", luks.Default(), 160*MiB, c.FS, nil))
	r := newMetaRounds(c, l.letter)
	l.failures = r.failures
	opened := 0

	for round := 0; round < 40; round++ {
		if err := l.open(); err != nil {
			r.failures.add("open", err.Error())

			continue
		}

		opened++

		r.run(round)
		l.forceClose(round)
	}

	r.summary(opened, 40)
	l.finish("lowresmeta", func() { r.run(1000) })
}

// metaRounds runs lowresMetaPS on a mounted volume and evaluates its output.
type metaRounds struct {
	c        *harness.Ctx
	letter   string
	failures failureCounts
	done     int // number of rounds that were completed
	checked  int // number of times that a file was checked
}

func newMetaRounds(c *harness.Ctx, letter string) *metaRounds {
	return &metaRounds{c: c, letter: letter, failures: failureCounts{}}
}

func (r *metaRounds) renderScript(seed int) string {
	flag := map[bool]string{true: "$true", false: "$false"}
	caps := r.c.FS.Caps()

	return harness.RenderPS(lowresMetaScript, map[string]string{
		"l":       r.letter,
		"seed":    fmt.Sprint(seed),
		"sparse":  flag[caps.Sparse],
		"streams": flag[caps.Streams],
	})
}

// run does one round and evaluates it.
func (r *metaRounds) run(round int) {
	r.judge(round, r.c.RunPS(r.renderScript(round), 10*time.Minute).Stdout)
}

func (r *metaRounds) judge(round int, out string) {
	bad := metaBadRE.FindAllString(out, -1)

	r.c.Expect(len(bad) == 0, "round %d: %s", round, report.Head(strings.Join(bad, "\n"), 3000))

	for _, m := range metaFailRE.FindAllStringSubmatch(out, -1) {
		r.failures.add(m[1], m[2])
	}

	for _, m := range metaCheckedRE.FindAllStringSubmatch(out, -1) {
		n, _ := strconv.Atoi(m[2])
		r.checked += n

		if m[1] == "changed" {
			r.done++
		}
	}
}

// summary logs what the rounds have done, and fails the test if this is too little to be
// meaningful.
func (r *metaRounds) summary(mounts, rounds int) {
	r.failures.log(r.c)
	r.c.Logf("low resources: %d/%d mounts, %d rounds done, %d file checks, %d allocations failed",
		mounts, rounds, r.done, r.checked, r.c.ExpectFaults())

	r.c.Expect(mounts >= 3 && r.done >= 3 && r.checked > 0,
		"too few mounts (%d), finished rounds (%d) or checks (%d)", mounts, r.done, r.checked)
}

// testLowresMetaPlain is the version of F21 for a plain disk. The filesystem's driver is the only
// one for which Driver Verifier makes allocations fail. Between rounds, where F21 opens and closes
// a container, the harness mounts and dismounts the volume by taking the disk online and offline.
func testLowresMetaPlain(c *harness.Ctx) {
	const rounds = 40
	// Create and mount the volume first, as allocations start failing one minute after booting.
	v := c.NewVolume(harness.VolumeSpec{ID: "lowresplain", Size: 160 * MiB})

	c.WaitFaults()

	r := &plainRounds{metaRounds: newMetaRounds(c, v.Letter), v: v}
	mounts := 0

	for round := range rounds {
		if round > 0 && !r.mount(round) {
			continue
		}

		mounts++

		c.Logf("round %d: mounted", round)
		r.run(round)
		r.unmount(round)
	}

	r.summary(mounts, rounds)

	// At the end, mount the volume and check once more what's left after the failures. Allocations are
	// still failing.
	mounted := wait.Until(5*time.Minute, 0, func() bool { return r.mount(1000) })

	c.Expect(mounted, "the volume could not be mounted at the end")
	r.run(1000)
	r.unmount(1000)
	v.HostCheck()
}

// plainRounds are the rounds on a plain disk, for which mounting and dismounting can also fail.
type plainRounds struct {
	*metaRounds
	v *harness.Volume
}

// view returns what Windows shows for the volume after a mount or dismount has failed.
func (r *plainRounds) view() string {
	return r.c.RunPS(fmt.Sprintf(`
Add-Type -Namespace LRM -Name Dev -MemberDefinition '[DllImport("kernel32.dll", CharSet = CharSet.Unicode)] public static extern uint QueryDosDevice(string name, System.Text.StringBuilder target, int max);'
$sb = New-Object System.Text.StringBuilder 1024
"--- %[1]s: -> " + $(if ([LRM.Dev]::QueryDosDevice('%[1]s:', $sb, 1024)) { $sb.ToString() } else { "(none)" })
"--- Win32_Volume"; Get-CimInstance Win32_Volume | Format-Table -AutoSize DriveLetter,FileSystem,Label,DeviceID | Out-String -Width 200
"--- disk %[2]d"; Get-Disk -Number %[2]d | Format-List Number,OperationalStatus,IsOffline | Out-String
"--- partitions"; Get-Partition -DiskNumber %[2]d -ErrorAction SilentlyContinue | Format-Table -AutoSize PartitionNumber,DriveLetter,Size,AccessPaths | Out-String -Width 300
"--- fltmc"; fltmc volumes`, r.v.Letter, r.v.Disk), 2*time.Minute).Stdout
}

func (r *plainRounds) mount(round int) bool {
	err := r.v.TryMount()

	if err == nil {
		return true
	}

	r.failures.add("mount", err.Error())
	r.c.Logf("round %d: mount failed (%s); the guest shows:\n%s", round, report.Head(err.Error(), 1500), r.view())
	// If a mount fails the disk stays online, perhaps without a drive letter. So take it offline using
	// its number, like when a user ejects it, so that for the next mount it's a new disk again.
	r.c.RunPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $true", r.v.Disk), 5*time.Minute)

	return false
}

func (r *plainRounds) unmount(round int) {
	logged := false
	err := wait.Tries(30, 2*time.Second, func() error {
		err := r.v.TryUnmount()

		if err != nil {
			r.failures.add("unmount", err.Error())

			if !logged {
				r.c.Logf("round %d: dismount failed (%v); the guest shows:\n%s", round, err, r.view())

				logged = true
			}
		}

		return err
	})

	if err != nil {
		r.failures.log(r.c)
	}

	r.c.Expect(err == nil, "round %d: the volume could not be dismounted in 30 attempts: %v", round, err)
}
