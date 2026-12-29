// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command wlvm is for using the Windows 11 test VM manually. It creates the VM's base image, starts
// and stops the VM, and runs commands in it, which also works while wltest is using it.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"volume-drivers.test/internal/common/dotenv"
	"volume-drivers.test/internal/runtime/vm"
)

const usage = `usage: wlvm [--ram DIR] COMMAND [ARGS]

  image ISO                    make the VM's base image from a Windows 11 DVD image
  start [--mem MIB]            boot a Windows without our drivers ("wltest install": with them)
  stop                         end the VM at once; all that it wrote is gone
  status                       QEMU's run state and the agent's
  ps [--as USER:PASSWORD] SCRIPT   run PowerShell in the guest (SCRIPT "-" reads stdin)
  push DIR FILE...             copy host files into a guest directory
  fetch FILE                   write a guest file to stdout
  attach [--nvme] [--removable] [--sector N] [--ro] ID IMAGE
                               hot-plug IMAGE as test disk ID (USB storage, or NVMe)
  detach ID                    unplug test disk ID (a surprise removal for the guest)
  screen FILE.png              save a screenshot
  key QCODE... | type TEXT     press keys together (ctrl alt delete) | type text (US layout)
  qmp COMMAND [JSON]           any QMP command (query-block, inject-nmi, ...)
  audit                        check /dev/kvm and the host's tools and firmware
`

// usageError is returned if the command line is invalid.
type usageError string

func (e usageError) Error() string {
	return string(e)
}

// exitCode is the exit code of a script run in the guest.
type exitCode int

func (e exitCode) Error() string {
	return fmt.Sprintf("exit code %d", int(e))
}

func main() {
	if err := dotenv.Load(); err != nil {
		os.Exit(explain(err))
	}

	ram := flag.String("ram", os.Getenv("WLTEST_RAM"),
		"the directory of the VM's layers and state (default: "+vm.DefaultRAM+"; env: WLTEST_RAM)")

	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }

	flag.Parse()

	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}

	exe, err := os.Executable()

	if err == nil {
		root := filepath.Dir(filepath.Dir(exe)) // the directory containing build/wlvm
		err = run(vm.New(root, *ram, os.TempDir()), root, flag.Arg(0), flag.Args()[1:])
	}

	os.Exit(explain(err))
}

// explain prints an error and returns the corresponding exit code.
func explain(err error) int {
	if err == nil {
		return 0
	}

	if code, ok := errors.AsType[exitCode](err); ok {
		return int(code)
	}

	fmt.Fprintln(os.Stderr, "wlvm:", err)

	if _, ok := errors.AsType[usageError](err); ok {
		return 2
	}

	return 1
}

func run(m *vm.Machine, root, name string, args []string) error {
	command, ok := listCommands(root)[name]

	if !ok {
		return usageError(fmt.Sprintf("unknown command %q (wlvm --help)", name))
	}

	if len(args) < command.min || command.max >= 0 && len(args) > command.max {
		return usageError(name + " needs " + command.needs)
	}

	if command.connect {
		if err := m.Connect(); err != nil {
			return err
		}
	}

	return command.run(m, args)
}
