package fs

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{ID: "P9", Name: "forced", Run: testForced, Bench: true, Title: "forced writes"})
}

func testForced(c *harness.Ctx) {
	c.Must(c.Guest.PushTree("/tmp/forced", `C:\forced`), "push")
	line := regexp.MustCompile(`(?m)^(RESULT|FAILED).*$`)
	w := c.NewVolume(harness.VolumeSpec{ID: "p9c", Size: 900 * MiB, Cached: true, FUA: true, NVMe: true})
	c.MustRunPS(`C:\forced\forced.exe `+w.Letter+`:\ prepare`, time.Minute*2)
	for _, n := range []int{1, 200, 1000, 4000, 12000} {
		// fragments the file using n writes to random blocks, which get committed together with others by
		// a flush at the end
		c.RunPS(fmt.Sprintf(`C:\\forced\\forced.exe %s:\\ one 4 0 %d`, w.Letter, n), 5*time.Minute)
		c.Flush(w.Letter)
		time.Sleep(4 * time.Second)
		b := w.Cache.Stats()
		began := time.Now()
		out := c.RunPS(fmt.Sprintf(`C:\\forced\\forced.exe %s:\\ one 4 1 100`, w.Letter), 5*time.Minute).Stdout
		_ = began
		a := w.Cache.Stats()
		if n >= 4000 {
			c.RunPS(fmt.Sprintf(`C:\forced\forced.exe %s:\ one 4 1 1`, w.Letter), 5*time.Minute)
			c.Must(w.Cache.CopyMedium(fmt.Sprintf("/tmp/p9_%d.img", n)), "copy")
		}
		c.Logf("P9 FRAG %d: writes %.2f KiB %.1f flushes %.2f reads %.2f %s", n, float64(a.Writes-b.Writes)/100, float64(a.BytesWritten-b.BytesWritten)/100/1024,
			float64(a.Flushes-b.Flushes)/100, float64(a.Reads-b.Reads)/100, strings.TrimSpace(line.FindString(out)))
	}
	w.Unplug()
	w.LastCheck()
}
