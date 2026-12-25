// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"fmt"
	"path/filepath"

	"volume-drivers.test/internal/runtime/agent"
)

const (
	firmware     = "/usr/share/OVMF/OVMF_CODE_4M.fd"
	firmwareVars = "/usr/share/OVMF/OVMF_VARS_4M.fd"
)

// hardware is what a QEMU is started with.
type hardware struct {
	disk   string // the system disk
	boot   string // a USB stick to boot from while that one is empty
	cdrom  string
	memory int // MiB
	cpus   int
	paused bool // the processors wait for "cont"
}

func (h hardware) args(dir string) []string {
	args := []string{
		"-name", "volume-drivers", "-enable-kvm", "-machine", "q35,accel=kvm", "-nodefaults",
		"-global", "ICH9-LPC.disable_s3=0", "-global", "ICH9-LPC.disable_s4=0",
		"-cpu", "host,hv_relaxed,hv_spinlocks=0x1fff,hv_vapic,hv_time,hv_vpindex,hv_synic,hv_stimer,hv_reset,hv_crash",
		"-smp", fmt.Sprintf("%d,sockets=1,cores=%[1]d,threads=1", h.cpus), "-m", fmt.Sprintf("%dM", h.memory),
		"-drive", "if=pflash,format=raw,unit=0,readonly=on,file=" + firmware,
		"-drive", "if=pflash,format=raw,unit=1,file=" + filepath.Join(dir, "firmware.fd"),
		// the layers are thrown away sooner or later: nothing has to survive a crash of the host. What the
		// guest frees on C: is freed in the layer (rotation_rate=1: an SSD, which Windows trims)
		"-drive", "id=disk0,if=none,file=" + h.disk + ",format=qcow2,cache=unsafe,discard=unmap,detect-zeroes=unmap",
		"-device", "ide-hd,drive=disk0,bus=ide.0,bootindex=1,rotation_rate=1",
		"-netdev", fmt.Sprintf("user,id=net0,hostfwd=tcp:%s-:%d", AgentAddress, agent.Port), "-device", "e1000e,netdev=net0",
		"-vga", "std", "-display", "vnc=127.0.0.1:0", "-device", "qemu-xhci,id=xhci", "-device", "usb-tablet,bus=xhci.0",
		"-device", "pcie-root-port,id=rp1,chassis=1,slot=1", "-device", "pcie-root-port,id=rp2,chassis=2,slot=2",
		"-qmp", "unix:" + filepath.Join(dir, "qmp.sock") + ",server=on,wait=off",
		"-qmp", "unix:" + filepath.Join(dir, "qmp-cli.sock") + ",server=on,wait=off", // wlvm's
		"-serial", "file:" + filepath.Join(dir, "serial.log"), "-rtc", "base=utc", "-msg", "timestamp=on",
		"-action", "reboot=shutdown,shutdown=pause,panic=none",
		"-D", filepath.Join(dir, "qemu.log"), "-d", "guest_errors",
		"-daemonize", "-pidfile", pidFile(dir),
	}

	if h.boot != "" {
		args = append(args, "-drive", "id=boot,if=none,file="+h.boot+",format=raw,cache=unsafe", "-device", "usb-storage,bus=xhci.0,drive=boot,removable=on,bootindex=0")
	}

	if h.cdrom != "" {
		args = append(args, "-drive", "id=cd,if=none,file="+h.cdrom+",media=cdrom,readonly=on", "-device", "ide-cd,drive=cd,bus=ide.2")
	}

	if h.paused {
		args = append(args, "-S")
	}

	return args
}
