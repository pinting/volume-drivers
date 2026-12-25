// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

//go:build !windows

package main

import "fmt"

func main() {
	fmt.Println("wlagent runs in the test VM: build it with GOOS=windows")
}
