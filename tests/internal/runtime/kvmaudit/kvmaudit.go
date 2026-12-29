// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

//go:build linux

// Package kvmaudit checks whether the host can run the test VM and build WinLUKS, i.e. that
// /dev/kvm can actually run guest code, and that the tools for virtualization and cross-compiling
// are installed.
package kvmaudit

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

var tools = []string{
	"qemu-system-x86_64", "qemu-img", "qemu-io", "7z", "wimlib-imagex", "mformat", "curl",
	"x86_64-w64-mingw32-gcc", "cmake", "ninja", "osslsigncode", "openssl", "cryptsetup", "go",
}

var firmware = []string{
	"/usr/share/OVMF/OVMF_CODE_4M.fd",
	"/usr/share/OVMF/OVMF_VARS_4M.fd",
}

// Audit prints the checks to w and returns the failures.
func Audit(w io.Writer) []string {
	fmt.Fprintln(w, "=== KVM & host tooling audit ===")

	failures := checkDevices(w)
	failures = append(failures, checkGuest(w)...)

	showNested(w)

	failures = append(failures, checkTools(w)...)

	return append(failures, checkFirmware(w)...)
}

func checkDevices(w io.Writer) []string {
	var failures []string

	for _, device := range []string{"/dev/kvm", "/dev/net/tun"} {
		_, err := os.Stat(device)
		usable := syscall.Access(device, 6) == nil // R_OK|W_OK

		fmt.Fprintf(w, "device %s: exists=%v rw=%v\n", device, err == nil, usable)

		if device == "/dev/kvm" && !usable {
			failures = append(failures, "/dev/kvm is not readable and writable")
		}
	}

	return failures
}

func checkGuest(w io.Writer) []string {
	out, halted, err := RunGuest()

	fmt.Fprintf(w, "raw KVM vCPU test: output=%q halted=%v err=%v\n", out, halted, err)

	if err != nil || out != "OK" || !halted {
		return []string{fmt.Sprintf("KVM doesn't run guest code: output %q, halted %v, %v", out, halted, err)}
	}

	return nil
}

func showNested(w io.Writer) {
	for _, module := range []string{"kvm_amd", "kvm_intel"} {
		path := "/sys/module/" + module + "/parameters/nested"

		if data, err := os.ReadFile(path); err == nil {
			fmt.Fprintf(w, "nested virtualization (%s): %s\n", path, strings.TrimSpace(string(data)))
		}
	}
}

func checkTools(w io.Writer) []string {
	var failures []string

	for _, tool := range tools {
		path, err := exec.LookPath(tool)

		fmt.Fprintf(w, "tool %s: %s\n", tool, path)

		if err != nil {
			failures = append(failures, "missing tool: "+tool)
		}
	}

	return failures
}

func checkFirmware(w io.Writer) []string {
	var failures []string

	for _, path := range firmware {
		_, err := os.Stat(path)

		fmt.Fprintf(w, "firmware %s: exists=%v\n", path, err == nil)

		if err != nil {
			failures = append(failures, "missing OVMF firmware: "+path)
		}
	}

	return failures
}
