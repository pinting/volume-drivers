// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// OwnResets returns the times Windows went down that nobody here caused, since the last call (the first one only
// starts the count). A crash dump tells of most crashes, but a triple fault, or a crash while the dump is written,
// leaves none: Windows is just up again a little later, without what it hadn't written yet, and a test that didn't
// need it at that moment passes. Windows notes at each boot after an unclean stop that there was one (event 41).
func (m *Machine) OwnResets() []string {
	out := m.Guest.Out(fmt.Sprintf(`
Get-WinEvent -FilterHashtable @{LogName='System'; ProviderName='Microsoft-Windows-Kernel-Power'; Id=41} -MaxEvents 50 -ErrorAction SilentlyContinue |
    Where-Object RecordId -gt %d | ForEach-Object {
        $code = ([xml]$_.ToXml()).Event.EventData.Data | Where-Object Name -eq 'BugcheckCode'
        'RESET {0} {1:HH:mm:ss}, bugcheck code {2}' -f $_.RecordId, $_.TimeCreated, $code.'#text'
    }
'LISTED'`, m.lastUnclean), 2*time.Minute)
	if !strings.Contains(out, "LISTED") {
		return nil // no answer: the next call counts them
	}
	var resets []string
	last := m.lastUnclean
	for _, l := range strings.Split(out, "\n") {
		f := strings.SplitN(strings.TrimSpace(l), " ", 3)
		if len(f) != 3 || f[0] != "RESET" {
			continue
		}
		if id, err := strconv.ParseInt(f[1], 10, 64); err == nil {
			last = max(last, id)
			resets = append(resets, f[2])
		}
	}
	first, cuts := !m.countsUnclean, m.cuts
	m.lastUnclean, m.countsUnclean, m.cuts = last, true, 0
	if first || len(resets) <= cuts {
		return nil
	}
	return resets
}
