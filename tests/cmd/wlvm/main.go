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
	code, err := run(vm.New(root, *ram, os.TempDir()), root, flag.Arg(0), flag.Args()[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "wlvm:", err)
		code = max(code, 1)
	}
	os.Exit(code)
}

func run(m *vm.Machine, root, cmd string, args []string) (int, error) {
	switch cmd { // those that don't talk to a VM that runs
	case "image":
		if len(args) != 1 {
			return 2, errors.New("image needs the DVD image")
		}
		iso, err := filepath.Abs(args[0])
		if err != nil {
			return 1, err
		}
		if err := m.Lock(); err != nil {
			return 1, err
		}
		return 0, m.BuildBase(iso, filepath.Join(root, "build", "guest", "wlagent.exe"))
	case "start":
		fs := flag.NewFlagSet("start", flag.ContinueOnError)
		fs.IntVar(&m.Memory, "mem", m.Memory, "MiB of memory")
		if err := fs.Parse(args); err != nil {
			return 2, err
		}
		if err := m.Lock(); err != nil {
			return 1, err
		}
		return 0, m.Use()
	case "stop":
		if err := m.Lock(); err != nil {
			return 1, err
		}
		return 0, m.Stop()
	case "audit":
		failures := kvmaudit.Audit(os.Stdout)
		for _, f := range failures {
			fmt.Fprintln(os.Stderr, "FAILED:", f)
		}
		return min(len(failures), 1), nil
	}

	if err := m.Connect(); err != nil {
		return 1, err
	}
	switch cmd {
	case "status":
		fmt.Printf("QEMU: %s\nagent: %s\n", m.Status(), m.AgentStatus())
		return 0, nil
	case "ps":
		return ps(m.Guest, args)
	case "push":
		if len(args) < 2 {
			return 2, errors.New("push needs a guest directory and files")
		}
		return 0, m.Guest.Push(args[0], args[1:]...)
	case "fetch":
		if len(args) != 1 {
			return 2, errors.New("fetch needs a guest file")
		}
		b, err := m.Guest.Fetch(args[0])
		_, _ = os.Stdout.Write(b)
		return 0, err
	case "attach":
		fs := flag.NewFlagSet("attach", flag.ContinueOnError)
		nvme := fs.Bool("nvme", false, "an NVMe disk instead of USB storage")
		removable := fs.Bool("removable", false, "USB: the removable-media bit")
		sector := fs.Int("sector", 512, "logical sector size")
		ro := fs.Bool("ro", false, "write-protected")
		if err := fs.Parse(args); err != nil || fs.NArg() != 2 {
			return 2, errors.New("attach needs an id and an image")
		}
		img, err := filepath.Abs(fs.Arg(1))
		if err != nil {
			return 1, err
		}
		return 0, m.Attach(fs.Arg(0), img, vm.DiskOpts{NVMe: *nvme, Removable: *removable, Sector: *sector, ReadOnly: *ro})
	case "detach":
		if len(args) != 1 {
			return 2, errors.New("detach needs an id")
		}
		return 0, m.Detach(args[0])
	case "screen":
		if len(args) != 1 {
			return 2, errors.New("screen needs a file name")
		}
		file, err := filepath.Abs(args[0])
		if err != nil {
			return 1, err
		}
		return 0, m.QMP("screendump", qmp.Args{"filename": file, "format": "png"}, nil)
	case "key":
		return 0, press(m, args...)
	case "type":
		if len(args) != 1 {
			return 2, errors.New("type needs one argument")
		}
		return 0, typeText(m, args[0])
	case "qmp":
		if len(args) < 1 || len(args) > 2 {
			return 2, errors.New("qmp needs a command and optionally its arguments as JSON")
		}
		var a qmp.Args
		if len(args) == 2 {
			if err := json.Unmarshal([]byte(args[1]), &a); err != nil {
				return 2, fmt.Errorf("arguments: %w", err)
			}
		}
		var out any
		if err := m.QMP(args[0], a, &out); err != nil {
			return 1, err
		}
		b, err := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return 0, err
	}
	return 2, fmt.Errorf("unknown command %q (wlvm --help)", cmd)
}

func ps(g *vm.Guest, args []string) (int, error) {
	fs := flag.NewFlagSet("ps", flag.ContinueOnError)
	timeout := fs.Duration("timeout", 30*time.Minute, "how long the script may run")
	as := fs.String("as", "", "another user than the administrator (USER:PASSWORD)")
	if err := fs.Parse(args); err != nil {
		return 2, err
	}
	if fs.NArg() != 1 {
		return 2, errors.New("ps needs a script")
	}
	if user, password, ok := strings.Cut(*as, ":"); ok {
		g = g.As(user, password)
	}
	script := fs.Arg(0)
	if script == "-" {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return 1, err
		}
		script = string(b)
	}
	res, err := g.PS(script, *timeout)
	os.Stdout.WriteString(res.Stdout)
	os.Stderr.WriteString(res.Stderr)
	return res.Code, err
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
