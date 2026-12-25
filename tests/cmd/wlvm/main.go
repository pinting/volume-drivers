// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command wlvm is for work on the Windows 11 test VM by hand: it makes the VM's base image, starts and stops the VM,
// and runs commands in it (also in the one that wltest is using).
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"volume-drivers.test/internal/runtime/kvmaudit"
	"volume-drivers.test/internal/runtime/qmp"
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

func main() {
	ram := flag.String("ram", os.Getenv("WLTEST_RAM"), "the directory of the VM's layers and state (default: "+vm.DefaultRAM+"; env: WLTEST_RAM)")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }

	flag.Parse()

	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}

	exe, _ := os.Executable()
	root := filepath.Join(filepath.Dir(exe), "..")
	err := run(vm.New(root, *ram, os.TempDir()), root, flag.Arg(0), flag.Args()[1:])
	var script exitCode
	var misuse usageError

	switch {
	case errors.As(err, &script):
		os.Exit(int(script))
	case err != nil:
		fmt.Fprintln(os.Stderr, "wlvm:", err)

		if errors.As(err, &misuse) {
			os.Exit(2)
		}

		os.Exit(1)
	}
}

// usageError is a command line that makes no sense.
type usageError string

func (e usageError) Error() string {
	return string(e)
}

// exitCode is that of a script that ran in the guest.
type exitCode int

func (e exitCode) Error() string {
	return fmt.Sprintf("exit code %d", int(e))
}

// command is one of wlvm's.
type command struct {
	min, max int    // how many arguments it takes (max -1: any number)
	needs    string // what they are
	run      func(m *vm.Machine, args []string) error
}

// commands talk to the VM that runs.
var commands = map[string]command{
	"status": {0, 0, "nothing more", func(m *vm.Machine, _ []string) error {
		fmt.Printf("QEMU: %s\nagent: %s\n", m.Status(), m.DescribeAgent())

		return nil
	}},
	"ps": {1, -1, "a script", ps},
	"push": {2, -1, "a guest directory and files", func(m *vm.Machine, args []string) error {
		return m.Guest.Push(args[0], args[1:]...)
	}},
	"fetch": {1, 1, "a guest file", func(m *vm.Machine, args []string) error {
		b, err := m.Guest.Fetch(args[0])
		_, _ = os.Stdout.Write(b)

		return err
	}},
	"attach": {2, -1, "an id and an image", attach},
	"detach": {1, 1, "an id", func(m *vm.Machine, args []string) error { return m.Detach(args[0]) }},
	"screen": {1, 1, "a file name", func(m *vm.Machine, args []string) error {
		file, err := filepath.Abs(args[0])

		if err != nil {
			return err
		}

		return m.QMP("screendump", qmp.Args{"filename": file, "format": "png"}, nil)
	}},
	"key":  {1, -1, "keys", func(m *vm.Machine, args []string) error { return press(m, args...) }},
	"type": {1, 1, "a text", func(m *vm.Machine, args []string) error { return typeText(m, args[0]) }},
	"qmp":  {1, 2, "a command and optionally its arguments as JSON", rawQMP},
}

// ownerCommands start, end or make a VM, or need none.
func ownerCommands(root string) map[string]command {
	return map[string]command{
		"image": {1, 1, "the DVD image", func(m *vm.Machine, args []string) error {
			iso, err := filepath.Abs(args[0])

			if err != nil {
				return err
			}

			if err := m.Lock(); err != nil {
				return err
			}

			return m.BuildBase(iso, filepath.Join(root, "build", "guest", "wlagent.exe"))
		}},
		"start": {0, -1, "nothing more", start},
		"stop": {0, 0, "nothing more", func(m *vm.Machine, _ []string) error {
			if err := m.Lock(); err != nil {
				return err
			}

			return m.Stop()
		}},
		"audit": {0, 0, "nothing more", func(*vm.Machine, []string) error {
			if failures := kvmaudit.Audit(os.Stdout); len(failures) > 0 {
				return errors.New("FAILED: " + strings.Join(failures, "\nFAILED: "))
			}

			return nil
		}},
	}
}

func run(m *vm.Machine, root, name string, args []string) error {
	cmd, owner := ownerCommands(root)[name]

	if !owner {
		var ok bool

		if cmd, ok = commands[name]; !ok {
			return usageError(fmt.Sprintf("unknown command %q (wlvm --help)", name))
		}
	}

	if len(args) < cmd.min || cmd.max >= 0 && len(args) > cmd.max {
		return usageError(name + " needs " + cmd.needs)
	}

	if !owner {
		if err := m.Connect(); err != nil {
			return err
		}
	}

	return cmd.run(m, args)
}

// parse reads a command's own flags, after which there must be n arguments.
func parse(fs *flag.FlagSet, args []string, n int) error {
	if err := fs.Parse(args); err != nil {
		return usageError(err.Error())
	}

	if fs.NArg() != n {
		return usageError(fmt.Sprintf("%s: %d arguments, not %d", fs.Name(), fs.NArg(), n))
	}

	return nil
}

func start(m *vm.Machine, args []string) error {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)

	fs.IntVar(&m.Memory, "mem", m.Memory, "MiB of memory")

	if err := parse(fs, args, 0); err != nil {
		return err
	}

	if err := m.Lock(); err != nil {
		return err
	}

	return m.Use()
}

func attach(m *vm.Machine, args []string) error {
	var o vm.DiskOpts
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)

	fs.BoolVar(&o.NVMe, "nvme", false, "an NVMe disk instead of USB storage")
	fs.BoolVar(&o.Removable, "removable", false, "USB: the removable-media bit")
	fs.IntVar(&o.Sector, "sector", 512, "logical sector size")
	fs.BoolVar(&o.ReadOnly, "ro", false, "write-protected")

	if err := parse(fs, args, 2); err != nil {
		return err
	}

	img, err := filepath.Abs(fs.Arg(1))

	if err != nil {
		return err
	}

	return m.Attach(fs.Arg(0), img, o)
}

func rawQMP(m *vm.Machine, args []string) error {
	var a qmp.Args

	if len(args) == 2 {
		if err := json.Unmarshal([]byte(args[1]), &a); err != nil {
			return usageError("arguments: " + err.Error())
		}
	}

	var out any

	if err := m.QMP(args[0], a, &out); err != nil {
		return err
	}

	b, err := json.MarshalIndent(out, "", "  ")

	fmt.Println(string(b))

	return err
}

func ps(m *vm.Machine, args []string) error {
	fs := flag.NewFlagSet("ps", flag.ContinueOnError)
	timeout := fs.Duration("timeout", 30*time.Minute, "how long the script may run")
	as := fs.String("as", "", "another user than the administrator (USER:PASSWORD)")

	if err := parse(fs, args, 1); err != nil {
		return err
	}

	g := m.Guest

	if user, password, ok := strings.Cut(*as, ":"); ok {
		g = g.As(user, password)
	}

	script := fs.Arg(0)

	if script == "-" {
		b, err := io.ReadAll(os.Stdin)

		if err != nil {
			return err
		}

		script = string(b)
	}

	res, err := g.RunPS(script, *timeout)

	os.Stdout.WriteString(res.Stdout)
	os.Stderr.WriteString(res.Stderr)

	if err == nil && res.Code != 0 {
		err = exitCode(res.Code)
	}

	return err
}

// press presses keys together.
func press(m *vm.Machine, codes ...string) error {
	keys := make([]map[string]string, len(codes))

	for i, k := range codes {
		keys[i] = map[string]string{"type": "qcode", "data": k}
	}

	return m.QMP("send-key", qmp.Args{"keys": keys}, nil)
}

// qcodes of the US layout's punctuation: the key, and whether it is shifted.
var punct = map[rune]struct {
	code  string
	shift bool
}{
	' ': {"spc", false}, '\n': {"ret", false}, '\t': {"tab", false},
	'-': {"minus", false}, '_': {"minus", true}, '=': {"equal", false}, '+': {"equal", true},
	'[': {"bracket_left", false}, '{': {"bracket_left", true}, ']': {"bracket_right", false}, '}': {"bracket_right", true},
	';': {"semicolon", false}, ':': {"semicolon", true}, '\'': {"apostrophe", false}, '"': {"apostrophe", true},
	',': {"comma", false}, '<': {"comma", true}, '.': {"dot", false}, '>': {"dot", true},
	'/': {"slash", false}, '?': {"slash", true}, '\\': {"backslash", false}, '|': {"backslash", true},
	'`': {"grave_accent", false}, '~': {"grave_accent", true},
	'!': {"1", true}, '@': {"2", true}, '#': {"3", true}, '$': {"4", true}, '%': {"5", true},
	'^': {"6", true}, '&': {"7", true}, '*': {"8", true}, '(': {"9", true}, ')': {"0", true},
}

func typeText(m *vm.Machine, text string) error {
	for _, r := range text {
		var codes []string

		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			codes = []string{string(r)}
		case r >= 'A' && r <= 'Z':
			codes = []string{"shift", string(unicode.ToLower(r))}
		default:
			p, ok := punct[r]

			if !ok {
				return fmt.Errorf("can't type %q", r)
			}

			codes = []string{p.code}

			if p.shift {
				codes = []string{"shift", p.code}
			}
		}

		if err := press(m, codes...); err != nil {
			return err
		}

		time.Sleep(30 * time.Millisecond)
	}

	return nil
}
