// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command wlagent is the service that runs the tests' commands in the test VM's Windows, and takes and
// gives files (the protocol: internal/runtime/agent). It starts with Windows, as LocalSystem, and needs
// neither PowerShell remoting nor anybody logged on. It is part of the VM's base image (vm/image).
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"volume-drivers.test/internal/runtime/agent"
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
	serial("started")

	for {
		select {
		case err := <-failed:
			serial("failed: " + err.Error())

			return true, 1 // (the service manager starts it again)
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				serial("stopping")
				status <- svc.Status{State: svc.StopPending}

				return false, 0
			}
		}
	}
}

// serial writes a line to the first serial port, which QEMU logs: it tells how far Windows came even if
// the network doesn't work.
func serial(line string) {
	f, err := os.OpenFile(`\\.\COM1`, os.O_WRONLY, 0)

	if err != nil {
		return
	}

	defer f.Close()

	fmt.Fprintf(f, "\r\nWLAGENT %s %s\r\n", time.Now().UTC().Format("15:04:05"), line)
}

func serve() error {
	a := &server{boot: bootID(), version: ownHash(), processes: map[int]*process{}}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /status", a.status)
	mux.HandleFunc("POST /run", a.run)
	mux.HandleFunc("POST /spawn", a.spawn)
	mux.HandleFunc("GET /process", a.process)
	mux.HandleFunc("POST /kill", a.kill)
	mux.HandleFunc("PUT /file", a.putFile)
	mux.HandleFunc("GET /file", a.getFile)
	mux.HandleFunc("PUT /tree", a.putTree)

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", agent.Port))

	if err != nil {
		return err
	}

	return http.Serve(ln, mux)
}

// bootID is the time of the boot, to the 100 ns: the same as long as this Windows runs, hibernation included.
func bootID() string {
	var info struct {
		BootTime, CurrentTime, TimeZoneBias int64
		TimeZoneID, Reserved                uint32
		BootTimeBias, SleepTimeBias         uint64
	}

	const systemTimeOfDayInformation = 3

	if err := windows.NtQuerySystemInformation(systemTimeOfDayInformation, ptr(&info), uint32(sizeof(info)), nil); err != nil {
		return "unknown"
	}

	// (setting the clock moves BootTime; its bias takes that out)
	return fmt.Sprintf("%x", uint64(info.BootTime)-info.BootTimeBias)
}

func ownHash() string {
	exe, err := os.Executable()

	if err != nil {
		return "unknown"
	}

	f, err := os.Open(exe)

	if err != nil {
		return "unknown"
	}

	defer f.Close()

	h := sha256.New()
	_, _ = io.Copy(h, f)

	return hex.EncodeToString(h.Sum(nil))
}
