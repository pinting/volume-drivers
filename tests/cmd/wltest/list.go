// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"fmt"

	"volume-drivers.test/internal/harness"
)

// printList prints which tests would be run or skipped.
func printList(selected harness.Selection, verifier bool) {
	instances, skipped := selected.Expand(false)
	low, lowSkipped := selected.Expand(true)

	if verifier {
		instances = append(instances, low...)
		skipped = append(skipped, lowSkipped...)
	}

	for _, instance := range instances {
		note := ""

		if instance.Test.Reboots {
			note = " (reboots)"
		}

		if instance.Test.LowResources {
			note = " (verifier low-resources pass)"
		}

		fmt.Printf("%-20s %-5s %s%s\n", instance.Name(), instance.LayerLabel(), instance.Test.Title, note)
	}

	for _, skip := range skipped {
		fmt.Printf("%-20s skip  %s\n", skip.Instance.Name(), skip.Why)
	}

	if !verifier && len(low) > 0 {
		fmt.Printf("(+%d low-resources instance(s) with --verifier)\n", len(low))
	}
}
