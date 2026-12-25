// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command wlagent is the service that runs the tests' commands in the test VM's Windows, and takes and
// gives files (the protocol: internal/runtime/agent). It starts with Windows, as LocalSystem, and needs
// neither PowerShell remoting nor anybody logged on. It is part of the VM's base image (vm/image).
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

	if err := serve(); err != nil { // (by hand, to try it out)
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

			return true, 1 // (the service manager starts it again)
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

// logSerial writes a line to the first serial port, which QEMU logs: it tells how far Windows came even if
// the network doesn't work.
func logSerial(line string) {
	f, err := os.OpenFile(`\\.\COM1`, os.O_WRONLY, 0)

	if err != nil {
		return
	}

	defer f.Close()

	fmt.Fprintf(f, "\r\nWLAGENT %s %s\r\n", time.Now().UTC().Format("15:04:05"), line)
}

