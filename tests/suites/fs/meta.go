package fs

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/qmp"
)

func init() {
	harness.Register(harness.Test{ID: "P10", Name: "meta", Run: testMeta, Bench: true, Title: "many files, and commits of them"})
	harness.Register(harness.Test{ID: "P11", Name: "fragmented", Run: testFrag, Bench: true, Title: "free space in many pieces"})
	harness.Register(harness.Test{ID: "P12", Name: "bigfolder", Run: testBigFolder, Bench: true, Title: "a folder with very many files"})
}

func testMeta(c *harness.Ctx) {
	c.Must(c.Guest.PushTree("/tmp/meta", `C:\meta`), "push")
	w := c.NewVolume(harness.VolumeSpec{ID: "p10", Size: 2048 * MiB, Cached: true, FUA: true, NVMe: true})
	stop := func() {}
	if prof := os.Getenv("P10_PROF"); prof != "" {
		stop = sample(c, prof)
	}
	b := w.Cache.Stats()
	out := c.RunPS(fmt.Sprintf(`C:\meta\meta.exe %s:\m %d`, w.Letter, harness.GetEnvInt("P10_FILES", 60000)), 30*time.Minute).Stdout
	stop()
	a := w.Cache.Stats()
	for _, l := range regexp.MustCompile(`(?m)^(RESULT|FAILED).*$`).FindAllString(out, -1) {
		c.Logf("P10 %s", strings.TrimSpace(l))
	}
	c.Logf("P10 RESULT disk: %d MiB written in %d writes, %d reads, %d flushes", (a.BytesWritten-b.BytesWritten)>>20, a.Writes-b.Writes, a.Reads-b.Reads, a.Flushes-b.Flushes)
	c.Expect(strings.Contains(out, "META_OK"), "%s", out)
	w.Unplug()
	w.LastCheck()
}

func testBigFolder(c *harness.Ctx) {
	c.Must(c.Guest.PushTree("/tmp/dirs", `C:\dirs`), "push")
	w := c.NewVolume(harness.VolumeSpec{ID: "p12", Size: 2048 * MiB, Cached: true, FUA: true, NVMe: true})
	n := harness.GetEnvInt("P12_FILES", 200000)
	for _, phase := range []string{"make", "use"} {
		out := c.RunPS(fmt.Sprintf(`C:\dirs\dirs.exe %s %s:\m %d`, phase, w.Letter, n), 30*time.Minute).Stdout
		for _, l := range regexp.MustCompile(`(?m)^(RESULT|FAILED).*$`).FindAllString(out, -1) {
			c.Logf("P12 %s", strings.TrimSpace(l))
		}
		c.Expect(strings.Contains(out, "DIRS_OK"), "%s", out)
		if phase == "make" {
			w.Remount()
		}
	}
	w.Unplug()
	w.LastCheck()
}

func testFrag(c *harness.Ctx) {
	c.Must(c.Guest.PushTree("/tmp/frag", `C:\frag`), "push")
	w := c.NewVolume(harness.VolumeSpec{ID: "p11", Size: 3072 * MiB, Cached: true, FUA: true, NVMe: true})
	stop := func() {}
	if prof := os.Getenv("P10_PROF"); prof != "" {
		stop = sample(c, prof)
	}
	b := w.Cache.Stats()
	out := c.RunPS(fmt.Sprintf(`C:\frag\frag.exe %s:\m %d`, w.Letter, harness.GetEnvInt("P11_MB", 1200)), 30*time.Minute).Stdout
	stop()
	a := w.Cache.Stats()
	for _, l := range regexp.MustCompile(`(?m)^(RESULT|FAILED).*$`).FindAllString(out, -1) {
		c.Logf("P11 %s", strings.TrimSpace(l))
	}
	c.Logf("P11 RESULT disk: %d MiB written in %d writes, %d reads, %d flushes", (a.BytesWritten-b.BytesWritten)>>20, a.Writes-b.Writes, a.Reads-b.Reads, a.Flushes-b.Flushes)
	c.Expect(strings.Contains(out, "FRAG_OK"), "%s", out)
	w.Unplug()
	w.LastCheck()
}

// sample writes the location and stack contents of the vCPUs to a file until the returned function
// is called.
func sample(c *harness.Ctx, path string) func() {
	c.Must(c.Guest.PushTree("/tmp/meta", `C:\meta`), "push")
	f, err := os.Create(path)
	c.Must(err, "profile")
	fmt.Fprintln(f, c.RunPS(`C:\meta\meta.exe bases`, time.Minute).Stdout)
	done := make(chan bool)
	var wg sync.WaitGroup
	wg.Add(1)
	rip, rsp := regexp.MustCompile(`RIP=([0-9a-f]+)`), regexp.MustCompile(`RSP=([0-9a-f]+)`)
	go func() {
		defer wg.Done()
		for n := 0; ; n++ {
			select {
			case <-done:
				return
			default:
			}
			for cpu := 0; cpu < harness.GetEnvInt("P10_CPUS", 6); cpu++ {
				var regs, stack string
				if c.VM.QMP("human-monitor-command", qmp.Args{"command-line": "info registers", "cpu-index": cpu}, &regs) != nil {
					continue
				}
				r, s := rip.FindStringSubmatch(regs), rsp.FindStringSubmatch(regs)
				if r == nil || s == nil {
					continue
				}
				at, _ := strconv.ParseUint(r[1], 16, 64)
				if at < 0xffff000000000000 || strings.Contains(regs, "HLT=1") {
					continue
				}
				_ = c.VM.QMP("human-monitor-command", qmp.Args{"command-line": "x /160gx 0x" + s[1], "cpu-index": cpu}, &stack)
				fmt.Fprintf(f, "S %d %d %s", time.Now().UnixMilli(), cpu, r[1])
				for _, l := range strings.Split(stack, "\n") {
					if _, v, ok := strings.Cut(l, ": "); ok {
						fmt.Fprintf(f, " %s", strings.TrimSpace(v))
					}
				}
				fmt.Fprintln(f)
			}
		}
	}()
	return func() {
		close(done)
		wg.Wait()
		// P10_ARRAY is the offset of an array of counters in the driver, relative to its base address.
		if off := harness.GetEnvInt("P10_ARRAY", 0); off != 0 {
			var out string
			for _, l := range strings.Split(c.RunPS(`C:\meta\meta.exe bases`, time.Minute).Stdout, "\n") {
				if p := strings.Fields(l); len(p) == 3 && strings.HasPrefix(strings.ToLower(p[2]), "btrfs") {
					base, _ := strconv.ParseUint(p[1], 16, 64)
					_ = c.VM.QMP("human-monitor-command", qmp.Args{"command-line": fmt.Sprintf("x /32gd 0x%x", base+uint64(off)), "cpu-index": 0}, &out)
					c.Logf("P10 RESULT array\n%s", out)
				}
			}
		}
		f.Close()
	}
}
