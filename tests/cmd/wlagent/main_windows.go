// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command wlagent is the service in the test VM that runs commands and transfers files for the
// tests. See internal/runtime/agent for the protocol. It's started along with Windows and runs as
// LocalSystem. It needs neither PowerShell remoting nor for anybody to be logged on. It's part of
// the VM's base image (vm/image).
package main

import (
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows/svc"
)

func main() {
	if service, _ := svc.IsWindowsService(); service {
		if err := svc.Run("wlagent", program{}); err != nil {
			os.Exit(1)
		}

		return
	}

	if err := serve(); err != nil { // started manually, for trying it out
		fmt.Fprintln(os.Stderr, "wlagent:", err)
		os.Exit(1)
	}
}

type program struct{}

func (program) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}

	failed := make(chan error, 1)

	go func() { failed <- serve() }()

	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}

	logSerial("started")

	for {
		select {
		case err := <-failed:
			logSerial("failed: " + err.Error())

			return true, 1 // makes the service manager restart it
		case request := <-requests:
			if request.Cmd == svc.Interrogate {
				status <- request.CurrentStatus

				continue
			}

			logSerial("stopping")

			status <- svc.Status{State: svc.StopPending}

			return false, 0
		}
	}
}

// logSerial writes a line to the first serial port, which QEMU writes to a file. This shows how far
// Windows got even if the network isn't working.
func logSerial(line string) {
	f, err := os.OpenFile(`\\.\COM1`, os.O_WRONLY, 0)

	if err != nil {
		return
	}

	defer f.Close()

	fmt.Fprintf(f, "\r\nWLAGENT %s %s\r\n", time.Now().UTC().Format("15:04:05"), line)
}
