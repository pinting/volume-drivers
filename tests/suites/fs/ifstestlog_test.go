// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import "testing"

const ifsSample = "+TEST+INFO : Status-Test: Read:Simple\r\n" +
	"+TEST+SEV2 : The length is wrong\r\n" +
	"Group : Read\r\n" +
	"Test : Simple\r\n" +
	"Status : 0xc0000001\r\n" +
	"WDKTUID=1\r\n" +
	"Group : not in an entry\r\n" +
	"+TEST+INFO : Status-Test: Write:Hole\r\n" +
	"+TEST+WARN : slow\r\n" +
	"+TEST+INFO : Status-Test: Read:Simple\r\n" +
	"+TEST+BLOCK : another test's entry\r\n" +
	"Group : Links\r\n" +
	"Test : Rename\r\n" +
	"EB8.EBC :  +TEST+INFO      : :: Status-Test: Locks:Key  \r\n" +
	"EB8.EBC :  +TEST+BLOCK     : Test         :OpLocks\r\n" +
	"Group        :OpLocks\r\n" +
	"Status       :C0000056 (IFSTEST_SETUP_NTAPI_CREATE_DIR_FAILURE)\r\n" +
	"WDKTUID: A72C4D26\r\n" +
	"+TEST+INFO : Status-Test: Close:Last\r\n"

func TestParseIfsTest(t *testing.T) {
	outcomes := parseIfsTest(ifsSample)

	want := map[string]string{
		"Read:Simple":  "FAIL",
		"Write:Hole":   "WARN",
		"Links:Rename": "BLOCK",
		"Locks:Key":    "PASS",
		"OpLocks:*":    "BLOCK",
		"Close:Last":   "PASS",
	}

	if len(outcomes) != len(want) {
		t.Errorf("%d tests, expected %d: %v", len(outcomes), len(want), outcomes)
	}

	for test, state := range want {
		if outcomes[test].State != state {
			t.Errorf("%s is %q, expected %q", test, outcomes[test].State, state)
		}

		if ok := state == "PASS" || state == "WARN"; outcomes[test].OK != ok {
			t.Errorf("%s: OK is %v", test, outcomes[test].OK)
		}
	}

	if detail := outcomes["Read:Simple"].Detail; detail != "The length is wrong Group : Read Test : Simple Status : 0xc0000001" {
		t.Errorf("the detail is %q", detail)
	}
}

func TestFindLastStarted(t *testing.T) {
	if last := findLastStarted(ifsSample); last != "Close:Last" {
		t.Errorf("the last test is %q", last)
	}

	if last := findLastStarted("nothing"); last != "" {
		t.Errorf("a test in an empty log: %q", last)
	}
}
