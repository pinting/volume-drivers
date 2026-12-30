// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	_ "embed"
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/runtime/vm"
)

//go:embed answer.ps1
var answerScript string

// RunAnswering runs a program in a console and types an answer followed by Enter. It returns the
// program's exit code and output.
func (c *Ctx) RunAnswering(program, args, answer string) (int, string) {
	out := c.MustRunPS(fmt.Sprintf("& {\n%s\n} %s %s %s", answerScript, vm.Quote(program), vm.Quote(args), vm.Quote(answer)), 5*time.Minute)
	at := strings.LastIndex(out, "RC=")

	var rc int

	_, err := fmt.Sscanf(out[max(at, 0):], "RC=%d", &rc)

	c.Must(err, "%s: no exit code in %q", program, out)

	return rc, out[:at]
}

// asksForYes is part of the question. It doesn't show the answer itself, so that nobody just copies it.
const asksForYes = "Type yes in uppercase"

// ExpectAsking checks that a program that formats a device asks first, and only goes on after YES
// in capital letters. unchanged is called after each other answer. In the end the device has been
// formatted.
func (c *Ctx) ExpectAsking(program, args string, unchanged func()) {
	for _, answer := range []string{"", "yes", "Y", "YES!", "no"} {
		rc, out := c.RunAnswering(program, args, answer)

		c.Expect(rc != 0 && strings.Contains(out, asksForYes) && strings.Contains(out, "Nothing was changed"),
			"%s %s after the answer %q: exit code %d:\n%s", program, args, answer, rc, out)
		c.Expect(answer != "" || !strings.Contains(out, "YES"), "%s shows the answer to type:\n%s", program, out)
		unchanged()
	}

	rc, out := c.RunAnswering(program, args, "YES")

	c.Expect(rc == 0 && strings.Contains(out, asksForYes), "%s %s after YES: exit code %d:\n%s", program, args, rc, out)
	c.Logf("%s: %s", program, strings.Join(strings.Fields(out), " "))
}
