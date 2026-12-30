// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:   "B36",
		Name: "btrfs-forced-writes",
		Run:  testForcedWrites,
		Title: "power cuts while programs write to four files and have each write forced to the disk (flushes, write-through, without the " +
			"cache): every write that was acknowledged is there, whether a commit has written it or the log",
	})
	register(harness.Test{
		ID:   "B38",
		Name: "btrfs-replay-cut",
		Run:  testReplayCut,
		Title: "the power fails while programs have writes forced to the disk, and fails again, several times, while the next mount " +
			"takes in the log: every write that was acknowledged is there in the end",
	})
}

type forcedCut struct {
	path  string
	acked string
	log   bool // the superblock should refer to a log
}

func testForcedWrites(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b36", Size: 1024 * mib, Cached: true, FUA: true, NVMe: c.Seed%2 == 1})

	tool, ack, out := c.Tool("forced.exe"), c.Tool("b36_ack.txt"), c.Tool("b36_out.txt")

	c.Expect(strings.Contains(c.RunPS(fmt.Sprintf(`%s prepare %s %d`, tool, v.Path("w"), c.Seed), 5*time.Minute).Stdout, "ALL GOOD"), "B36: making the files")
	c.Flush(v.Letter)
	c.Remove(ack)

	pid := c.Spawn(fmt.Sprintf(`%s run %s %d %s`, tool, v.Path("w"), c.Seed, ack), out)
	writing := wait.Until(time.Minute, time.Second, func() bool { return len(strings.Fields(c.ReadText(ack))) == 4 })

	c.Expect(writing, "B36: nothing was written: %s", c.ReadText(out))

	random := rand.New(rand.NewPCG(c.Seed, 36))
	kept := []float64{0, 0.5, 0.9}
	cuts := make([]forcedCut, 12)
	logs := 0
	began, before := time.Now(), v.Cache.Stats()

	for i := range cuts {
		time.Sleep(time.Duration(random.IntN(5000)) * time.Millisecond)

		cut := &cuts[i]
		cut.path = c.Path(fmt.Sprintf("b36_cut%d.img", i))
		cut.acked = strings.Join(strings.Fields(c.ReadText(ack)), " ")

		result, err := v.Cache.CopyAfterCut(cut.path, random.Uint64(), kept[i%len(kept)])

		c.Must(err, "copying the disk")

		c.Logf("B36: cut %d: %v, acknowledged %s", i, result, cut.acked)
	}

	after := v.Cache.Stats()
	c.Logf("B36: %.0f s, %d MiB written, %d flushes", time.Since(began).Seconds(), (after.BytesWritten-before.BytesWritten)>>20, after.Flushes-before.Flushes)
	c.Expect(c.Guest.Alive(pid), "B36: the program stopped: %s", report.Tail(c.ReadText(out), 1500))
	c.Guest.Kill(pid)
	v.Eject()

	v.Cache = nil // from now on use the image file directly
	var bad []string

	for i, cut := range cuts {
		c.Must(os.Rename(cut.path, v.Image), "bringing back the copy")

		if hasLog(c, v) {
			cut.log = true
			logs++
		}

		// keep the file system as it was after the power cut
		if keep := os.Getenv("B36_KEEP"); keep != "" {
			name := filepath.Join(keep, fmt.Sprintf("cut%d", i))

			c.Must(os.Rename(v.ExtractImage(), name+".img"), "keeping the copy")
			c.Must(os.WriteFile(name+".acked", []byte(fmt.Sprintf("%d %s", c.Seed, cut.acked)), 0o644), "keeping the numbers")
		}

		v.Insert()

		checked := strings.TrimSpace(c.RunPS(fmt.Sprintf(`%s check %s %d %s 2>&1 | Out-String; try { [IO.File]::WriteAllText('%s', 'x'); 'WRITABLE' } catch { "$_" }`,
			tool, v.Path("w"), c.Seed, cut.acked, v.Path("new.txt")), 5*time.Minute).Stdout)

		c.Logf("B36: cut %d (log: %v): %s", i, cut.log, strings.ReplaceAll(checked, "\r\n", "; "))

		if !strings.Contains(checked, "ALL GOOD") || !strings.Contains(checked, "WRITABLE") {
			bad = append(bad, fmt.Sprintf("cut %d (log: %v): %s", i, cut.log, checked))
		}

		v.CheckOut()
	}

	c.Expect(len(bad) == 0, "B36: %s", strings.Join(bad, "\n"))
	c.Expect(logs > 0, "B36: no cut has a log")
	v.Done()
}

// testReplayCut cuts the power, and then cuts it again before one of the first writes during each
// of the following mounts.
func testReplayCut(c *harness.Ctx) {
	// We have to restart a USB disk to enable its cache. Windows already mounts a plain volume before that,
	// and if the power is cut then the disk doesn't come back.
	nvme := c.Seed%2 == 1 || !c.Enc.IsEncrypted()
	v := c.NewVolume(harness.VolumeSpec{ID: "b38", Size: 1024 * mib, Cached: true, FUA: true, NVMe: nvme})

	tool, ack, out := c.Tool("forced.exe"), c.Tool("b38_ack.txt"), c.Tool("b38_out.txt")

	c.Expect(strings.Contains(c.RunPS(fmt.Sprintf(`%s prepare %s %d`, tool, v.Path("w"), c.Seed), 5*time.Minute).Stdout, "ALL GOOD"), "B38: making the files")
	c.Flush(v.Letter)
	c.Remove(ack)

	pid := c.Spawn(fmt.Sprintf(`%s run %s %d %s`, tool, v.Path("w"), c.Seed, ack), out)
	writing := wait.Until(time.Minute, time.Second, func() bool { return len(strings.Fields(c.ReadText(ack))) == 4 })

	c.Expect(writing, "B38: nothing was written: %s", c.ReadText(out))

	random := rand.New(rand.NewPCG(c.Seed, 38))
	cuts := make([]forcedCut, 4)

	for i := range cuts {
		time.Sleep(time.Duration(1000+random.IntN(4000)) * time.Millisecond)

		cut := &cuts[i]
		cut.path = c.Path(fmt.Sprintf("b38_cut%d.img", i))
		cut.acked = strings.Join(strings.Fields(c.ReadText(ack)), " ")

		_, err := v.Cache.CopyAfterCut(cut.path, random.Uint64(), 0.5)

		c.Must(err, "copying the disk")
	}

	c.Guest.Kill(pid)
	v.Eject()

	var bad []string
	inReplay, stillLog := 0, 0
	atom := v.Spec.DiskSector

	if v.Container != nil {
		atom = max(atom, v.Container.Sector)
	}

	for i, cut := range cuts {
		c.Must(os.Rename(cut.path, v.Image), "bringing back the copy")

		log := hasLog(c, v)

		// keep the file system as it was after the power cut and before each mount
		save := func(name string) {
			if keep := os.Getenv("B36_KEEP"); keep != "" {
				out, err := exec.Command("cp", "--sparse=always", v.Image, filepath.Join(keep, fmt.Sprintf("cut%d_%s.img", i, name))).CombinedOutput()

				c.Must(err, "keeping the copy: %s", out)
			}
		}

		for n := range 5 {
			save(fmt.Sprint(n))

			before := hasLog(c, v)
			v.Cache = c.CacheDisk(fmt.Sprintf("b38_%d_%d", i, n), v.Image, atom)
			result := make(chan string, 1)
			seed, kept := random.Uint64(), float64(n%3)*0.45

			go func() { result <- fmt.Sprint(v.Cache.CrashWithin(12, seed, kept)) }()

			time.Sleep(50 * time.Millisecond)

			// Windows doesn't find the disk if the power fails while it's still looking at it.
			plugged := v.TryPlug(20 * time.Second)
			mounted := plugged == nil && v.TryMount() == nil
			cutResult := <-result

			c.Expect(plugged == nil || !strings.Contains(cutResult, "idle"), "B38: %v", plugged)
			v.UnplugDead()
			v.Cache.Stop()
			v.Cache = nil

			after := hasLog(c, v)
			c.Logf("B38: cut %d.%d: %s; log %v -> %v; mounted: %v", i, n, cutResult, before, after, mounted)

			if before {
				inReplay++
			}

			if before && after {
				stillLog++
			}
		}

		save("end")
		v.Insert()

		checked := strings.TrimSpace(c.RunPS(fmt.Sprintf(`%s check %s %d %s 2>&1 | Out-String; try { [IO.File]::WriteAllText('%s', 'x'); 'WRITABLE' } catch { "$_" }`,
			tool, v.Path("w"), c.Seed, cut.acked, v.Path("new.txt")), 5*time.Minute).Stdout)

		c.Logf("B38: cut %d (log: %v): %s", i, log, strings.ReplaceAll(checked, "\r\n", "; "))

		if !strings.Contains(checked, "ALL GOOD") || !strings.Contains(checked, "WRITABLE") {
			bad = append(bad, fmt.Sprintf("cut %d (log: %v): %s", i, log, checked))
		}

		v.CheckOut()
	}

	c.Expect(len(bad) == 0, "B38: %s", strings.Join(bad, "\n"))
	c.Expect(stillLog > 0, "B38: no mount was cut before it had taken in the log (%d with one)", inReplay)
	v.Done()
}

// hasLog returns whether the volume's superblock refers to a log. The disk must not be attached.
func hasLog(c *harness.Ctx, v *harness.Volume) bool {
	superblock, err := v.ReadOnHost(superblockAt, 4096)

	c.Must(err, "reading the superblock")

	return binary.LittleEndian.Uint64(superblock[0x60:]) != 0
}
