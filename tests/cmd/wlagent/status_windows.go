// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// getBootID returns the boot time in units of 100 ns. This doesn't change until Windows is
// restarted, and stays the same after hibernation.
func getBootID() string {
	const systemTimeOfDayInformation = 3

	var info struct {
		BootTime      int64
		CurrentTime   int64
		TimeZoneBias  int64
		TimeZoneID    uint32
		Reserved      uint32
		BootTimeBias  uint64
		SleepTimeBias uint64
	}

	err := windows.NtQuerySystemInformation(systemTimeOfDayInformation, unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), nil)

	if err != nil {
		return "unknown"
	}

	// setting the clock changes BootTime, and subtracting the bias undoes this
	return fmt.Sprintf("%x", uint64(info.BootTime)-info.BootTimeBias)
}

func hashProgram() string {
	exe, err := os.Executable()

	if err != nil {
		return "unknown"
	}

	file, err := os.Open(exe)

	if err != nil {
		return "unknown"
	}

	defer file.Close()

	hash := sha256.New()

	if _, err := io.Copy(hash, file); err != nil {
		return "unknown"
	}

	return hex.EncodeToString(hash.Sum(nil))
}

// findMissing returns which part of starting Windows the tests still have to wait for, or "" if
// it's finished.
func findMissing() string {
	if missing := findMissingService(); missing != "" {
		return missing
	}

	who, err := getDesktopUser()

	if err != nil {
		return "the user to be logged on"
	}

	defer who.close()

	user, err := who.token.GetTokenUser()

	if err != nil {
		return "the user's name"
	}

	name, _, _, err := user.User.Sid.LookupAccount("")

	if err != nil || name == "defaultuser0" {
		return "Windows Setup" // this is the user that it runs as
	}

	return ""
}

func findMissingService() string {
	manager, err := mgr.Connect()

	if err != nil {
		return "the service manager"
	}

	defer manager.Disconnect()

	for _, name := range []string{"Winmgmt", "PlugPlay", "LanmanServer"} {
		if !isRunning(manager, name) {
			return "the service " + name
		}
	}

	return ""
}

func isRunning(manager *mgr.Mgr, name string) bool {
	service, err := manager.OpenService(name)

	if err != nil {
		return false
	}

	defer service.Close()

	status, err := service.Query()

	return err == nil && status.State == svc.Running
}
