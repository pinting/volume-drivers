// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"io"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:   "L14",
		Name: "keytraces",
		Run:  testKeyTraces,
		Title: "a volume is closed right after many threads have used it: nothing of its key is left in the memory, not even where " +
			"Windows saves the registers of interrupted code (KEYTRACE_ROUNDS=3)",
	})
}

const keyTracePayload = 64 * MiB

func testKeyTraces(c *harness.Ctx) {
	container := c.CreatePatternContainer("l14", luks.Default(), keyTracePayload, c.Seed)

	c.ProtectHeader(container)

	key, err := luks.DumpVolumeKey(container.Path, []byte(passphrase), "")

	c.Must(err, "reading the volume key")

	disk := c.Attach("l14", container.Path, harness.DiskOpts{NVMe: true})
	rounds := harness.GetEnvInt("KEYTRACE_ROUNDS", 3)

	var traces []string

	for round := range rounds {
		volume := openDevice(c, fmt.Sprintf("disk%d", disk), "")

		if round == 0 {
			c.Expect(findKey(c, key) != "", "the memory search doesn't find the key of an open volume: it would prove nothing")
		}

		useFromManyThreads(c, volume.device, uint64(round))
		volume.close(c)

		if trace := findKey(c, key); trace != "" {
			traces = append(traces, fmt.Sprintf("round %d: %s", round+1, trace))
			c.Logf("L14, round %d: %s", round+1, trace)
		}
	}

	c.Expect(len(traces) == 0, "the key was in the memory after %d of %d rounds:\n%s", len(traces), rounds,
		strings.Join(traces, "\n"))
}

func useFromManyThreads(c *harness.Ctx, device string, round uint64) {
	run := guesttools.BlkRun{
		Device:     device,
		Seed:       c.Seed + round,
		Epochs:     6,
		IOs:        2000,
		Threads:    12,
		MaxSectors: 128,
		Flags:      []string{"--fresh"},
	}

	code, out := c.Run(c.Tool("blktest.exe")+" "+run.Args(), 10*time.Minute)

	c.Expect(code == 0 && strings.Contains(out, "BLKTEST_OK"), "blktest failed:\n%s", report.Tail(out, 2000))
}

// findKey searches the guest's memory for the key. It returns the locations, or "" if it's not
// there.
func findKey(c *harness.Ctx, key []byte) string {
	var context []string

	err := c.VM.ScanRAM(c.Path("ram.elf"), func(memory io.Reader) error {
		var err error

		_, context, err = luks.FindKeys(memory, map[string][]byte{"key": key})

		return err
	})

	c.Must(err, "searching the guest's memory")

	return strings.Join(context, "\n")
}
