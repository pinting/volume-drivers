// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

// tryTool runs the guest tool, and returns its output and whether it was successful.
func tryTool(c *harness.Ctx, command, args string) (string, bool) {
	line := fmt.Sprintf(`cmd /c "%s %s %s 2>&1"
if ($LASTEXITCODE) { 'exit code 0x{0:x}' -f $LASTEXITCODE }`, c.Tool("btrtest.exe"), command, args)
	out := strings.TrimSpace(c.RunPS(line, 20*time.Minute).Stdout)

	return out, strings.Contains(out, strings.ToUpper(command)+"_OK")
}

// runTool runs the guest tool and returns its output. The test fails if this isn't successful.
func runTool(c *harness.Ctx, command, args string) string {
	out, ok := tryTool(c, command, args)

	c.Expect(ok, "btrtest %s %s failed:\n%s", command, args, report.Tail(out, 2000))

	return out
}

var scrubRE = regexp.MustCompile(`SCRUB errors=(\d+) recovered=(\d+)`)

// scrub runs a scrub, and returns how many errors were found and how many were repaired.
func scrub(c *harness.Ctx, letter string) (int, int) {
	out := runTool(c, "scrub", letter)
	found := scrubRE.FindStringSubmatch(out)

	c.Expect(found != nil, "scrub says:\n%s", out)

	errors, _ := strconv.Atoi(found[1])
	recovered, _ := strconv.Atoi(found[2])

	return errors, recovered
}

// checkClean checks that a scrub doesn't find any errors.
func checkClean(c *harness.Ctx, letter, when string) {
	errors, recovered := scrub(c, letter)

	c.Expect(errors == 0, "%s, %s: a scrub finds %d errors (%d repaired)", c.Test.ID, when, errors, recovered)
}

// waitVolumeScript waits until the volume with this drive letter ({{l}}) can be used.
const waitVolumeScript = `
for ($i = 0; $i -lt 30 -and -not (Test-Path {{l}}:\); $i++) { Start-Sleep 1 }
if (-not (Test-Path {{l}}:\)) { throw 'the volume {{l}}: is not there' }
`

// renderPS replaces {{l}} in a script with a volume's drive letter, and fills in any other values.
func renderPS(script, letter string, values ...any) string {
	vars := map[string]string{"l": letter}

	for i := 0; i < len(values); i += 2 {
		vars[values[i].(string)] = fmt.Sprint(values[i+1])
	}

	return harness.RenderPS(script, vars)
}

func waitVolume(c *harness.Ctx, letter string) {
	c.MustRunPS(renderPS(waitVolumeScript, letter), 2*time.Minute)
}
