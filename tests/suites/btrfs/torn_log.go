// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"math/rand/v2"
	"os/exec"
	"strings"
	"time"

	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

// Disks only guarantee that they write 512 bytes in one piece, even if Windows claims it's 4 KB.
const smallestAtom = 512

func init() {
	register(harness.Test{
		ID:   "B43",
		Name: "btrfs-replay-each-write",
		Run:  testReplayEachWrite,
		Title: "the power fails during each single write and flush of a mount that takes in the log, on a disk that only writes 512 bytes in " +
			"one piece: every write that was acknowledged is there after the next mount",
	})
	register(harness.Test{
		ID:   "B44",
		Name: "btrfs-torn-log",
		Run:  testTornLog,
		Title: "power cuts during forced writes, on a disk that only writes 512 bytes in one piece, encrypted with 4 KB sectors " +
			"and CBC if the volume is encrypted: every write that was acknowledged is there",
	})
}

// tornVolume is a volume with the files of forced.exe, in a state that can be brought back.
type tornVolume struct {
	*harness.Volume
	c     *harness.Ctx
	tool  string
	ack   string
	saved string // copy of the disk that each cut starts with
	cuts  int
}

func newTornVolume(c *harness.Ctx, id string) *tornVolume {
	spec := harness.VolumeSpec{ID: id, Size: 1024 * mib, FUA: true, NVMe: true}

	if c.Enc.IsEncrypted() {
		spec.Format = luks.LUKS2("aes-cbc-plain64", 256, 4096)
	}

	t := &tornVolume{Volume: c.NewVolume(spec), c: c, tool: c.Tool("forced.exe"), ack: c.Tool(id + "_ack.txt"), saved: c.Path(id + "_saved.img")}
	made := c.RunPS(fmt.Sprintf(`%s prepare %s %d`, t.tool, t.Path("w"), c.Seed), 5*time.Minute).Stdout

	c.Expect(strings.Contains(made, "ALL GOOD"), "%s: making the files: %s", id, made)
	t.Eject()
	t.copyImage(t.Image, t.saved)

	return t
}

func (t *tornVolume) copyImage(from, to string) {
	out, err := exec.Command("cp", "--sparse=always", from, to).CombinedOutput()

	t.c.Must(err, "copying the disk: %s", out)
}

// restore brings back the saved disk, with a new cache in front of it.
func (t *tornVolume) restore() {
	t.copyImage(t.saved, t.Image)
	t.addCache()
}

func (t *tornVolume) addCache() {
	t.cuts++
	t.Cache = t.c.CacheDisk(fmt.Sprintf("%s_%d", t.Spec.ID, t.cuts), t.Image, smallestAtom)
}

func (t *tornVolume) removeDead() {
	t.UnplugDead()
	t.Cache.Stop()
	t.Cache = nil
}

// write starts the writes and waits until each of the four files has had one.
func (t *tornVolume) write() int {
	out := t.c.Tool(t.Spec.ID + "_out.txt")

	t.c.Remove(t.ack)

	pid := t.c.Spawn(fmt.Sprintf(`%s run %s %d %s`, t.tool, t.Path("w"), t.c.Seed, t.ack), out)
	writing := wait.Until(time.Minute, 200*time.Millisecond, func() bool { return len(strings.Fields(t.c.ReadText(t.ack))) == 4 })

	t.c.Expect(writing, "%s: nothing was written: %s", t.Spec.ID, t.c.ReadText(out))

	return pid
}

func (t *tornVolume) acknowledged() string {
	return strings.Join(strings.Fields(t.c.ReadText(t.ack)), " ")
}

// check mounts the volume and returns what's wrong with the files.
func (t *tornVolume) check(acked string) string {
	t.Insert()

	out := t.c.RunPS(fmt.Sprintf(`%s check %s %d %s 2>&1 | Out-String`, t.tool, t.Path("w"), t.c.Seed, acked), 5*time.Minute).Stdout

	good := strings.Contains(out, "ALL GOOD")

	if !good { // CheckOut can fail too, and this says more
		t.c.Logf("%s: %s", t.Spec.ID, strings.TrimSpace(out))
	}

	t.CheckOut()

	if good {
		return ""
	}

	return strings.TrimSpace(out)
}

func testReplayEachWrite(c *harness.Ctx) {
	t := newTornVolume(c, "b43")
	random := rand.New(rand.NewPCG(c.Seed, 43))
	acked := ""

	// The last commit can be so recent that there's no log.
	for try := 0; ; try++ {
		c.Expect(try < 10, "B43: there was never a log")

		t.restore()
		t.Insert()

		pid := t.write()

		time.Sleep(time.Duration(random.IntN(3000)) * time.Millisecond)
		t.Cache.CrashWithin(60, random.Uint64(), 0.5)
		c.Guest.Kill(pid)
		t.removeDead()

		if hasLog(c, t.Volume) {
			acked = t.acknowledged()

			break
		}
	}

	t.copyImage(t.Image, t.saved)

	var bad []string
	takenIn, slow := 0, 0

	for k, idle := 1, false; !idle; k++ {
		c.Expect(k < 400, "B43: the mount doesn't stop writing")
		t.restore()

		result := make(chan string, 1)
		seed := random.Uint64()

		go func() { result <- t.Cache.CrashAt(k, seed, 0.5).String() }()

		time.Sleep(50 * time.Millisecond)

		// Windows already flushes a disk while finding out what it is. If the power fails then, it never
		// finds it.
		plugged := t.TryPlug(20 * time.Second)
		if plugged == nil {
			_ = t.TryMount()
		}

		cut := <-result
		idle = strings.Contains(cut, "idle")

		c.Expect(plugged == nil || !idle, "B43: %v", plugged)
		t.removeDead()

		log := hasLog(c, t.Volume)
		c.Logf("B43: %s; log still there: %v", cut, log)
		faults := t.check(acked)

		if !log {
			takenIn++
		}

		if faults != "" {
			bad = append(bad, fmt.Sprintf("cut at request %d: %s", k, faults))
		}

		// The mount takes in the log before it does anything else. If that's still there, it only was slower
		// than CrashAt waits, so do this one again.
		if idle && log {
			slow++
			c.Expect(slow < 5, "B43: no mount took in the log")

			idle = false
			k--
		}
	}

	c.Expect(len(bad) == 0, "B43: %s", strings.Join(bad, "\n"))
	c.Expect(takenIn > 0, "B43: no mount took in the log")
	t.Done()
}

func testTornLog(c *harness.Ctx) {
	t := newTornVolume(c, "b44")
	random := rand.New(rand.NewPCG(c.Seed, 44))

	var bad []string
	logs := 0

	for range 20 {
		t.restore()
		t.Insert()

		pid := t.write()

		time.Sleep(time.Duration(random.IntN(1500)) * time.Millisecond)
		cut := t.Cache.CrashWithin(60, random.Uint64(), 0.6).String()
		c.Guest.Kill(pid)
		t.removeDead()

		if hasLog(c, t.Volume) {
			logs++
		}

		acked := t.acknowledged()
		faults := t.check(acked)

		c.Logf("B44: %s; acknowledged %s; good: %v", cut, acked, faults == "")

		if faults != "" {
			bad = append(bad, fmt.Sprintf("%s: %s", cut, faults))
		}
	}

	c.Expect(len(bad) == 0, "B44: %s", strings.Join(bad, "\n"))
	c.Expect(logs > 0, "B44: there was never a log")
	t.Done()
}
