// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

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

	"volume-drivers.test/internal/runtime/kvmaudit"
	"volume-drivers.test/internal/runtime/qmp"
	"volume-drivers.test/internal/runtime/vm"
)

// command is a command of wlvm.
type command struct {
	min   int
	max   int    // number of arguments, or -1 for any
	needs string // description of the arguments
	// Whether it needs a connection to the running VM. The other commands start, stop or create one,
	// or don't need one.
	connect bool
	run     func(m *vm.Machine, args []string) error
}

func listCommands(root string) map[string]command {
	agent := filepath.Join(root, "build", "guest", "wlagent.exe")

	return map[string]command{
		"image": {
			min:   1,
			max:   1,
			needs: "the DVD image",
			run:   func(m *vm.Machine, args []string) error { return buildImage(m, args[0], agent) },
		},
		"start":  {max: -1, needs: "nothing more", run: start},
		"stop":   {needs: "nothing more", run: stop},
		"audit":  {needs: "nothing more", run: audit},
		"status": {needs: "nothing more", connect: true, run: showStatus},
		"ps":     {min: 1, max: -1, needs: "a script", connect: true, run: runScript},
		"push":   {min: 2, max: -1, needs: "a guest directory and files", connect: true, run: push},
		"fetch":  {min: 1, max: 1, needs: "a guest file", connect: true, run: fetch},
		"attach": {min: 2, max: -1, needs: "an id and an image", connect: true, run: attach},
		"detach": {min: 1, max: 1, needs: "an id", connect: true, run: detach},
		"screen": {min: 1, max: 1, needs: "a file name", connect: true, run: saveScreen},
		"key":    {min: 1, max: -1, needs: "keys", connect: true, run: pressKeys},
		"type":   {min: 1, max: 1, needs: "a text", connect: true, run: typeText},
		"qmp":    {min: 1, max: 2, needs: "a command and optionally its arguments as JSON", connect: true, run: runQMP},
	}
}

// parseFlags parses the flags of a command, which have to be followed by n arguments.
func parseFlags(flags *flag.FlagSet, args []string, n int) error {
	if err := flags.Parse(args); err != nil {
		return usageError(err.Error())
	}

	if flags.NArg() != n {
		return usageError(fmt.Sprintf("%s: %d arguments, not %d", flags.Name(), flags.NArg(), n))
	}

	return nil
}

func buildImage(m *vm.Machine, iso, agent string) error {
	path, err := filepath.Abs(iso)

	if err != nil {
		return err
	}

	if err := m.Lock(); err != nil {
		return err
	}

	return m.BuildBase(path, agent)
}

func start(m *vm.Machine, args []string) error {
	flags := flag.NewFlagSet("start", flag.ContinueOnError)

	flags.IntVar(&m.Memory, "mem", m.Memory, "MiB of memory")

	if err := parseFlags(flags, args, 0); err != nil {
		return err
	}

	if err := m.Lock(); err != nil {
		return err
	}

	return m.Use()
}

func stop(m *vm.Machine, _ []string) error {
	if err := m.Lock(); err != nil {
		return err
	}

	return m.Stop()
}

func audit(*vm.Machine, []string) error {
	failures := kvmaudit.Audit(os.Stdout)

	if len(failures) > 0 {
		return errors.New("FAILED: " + strings.Join(failures, "\nFAILED: "))
	}

	return nil
}

func showStatus(m *vm.Machine, _ []string) error {
	fmt.Printf("QEMU: %s\nagent: %s\n", m.Status(), m.DescribeAgent())

	return nil
}

func runScript(m *vm.Machine, args []string) error {
	flags := flag.NewFlagSet("ps", flag.ContinueOnError)
	timeout := flags.Duration("timeout", 30*time.Minute, "how long the script may run")
	as := flags.String("as", "", "another user than the administrator (USER:PASSWORD)")

	if err := parseFlags(flags, args, 1); err != nil {
		return err
	}

	guest := m.Guest

	if user, password, ok := strings.Cut(*as, ":"); ok {
		guest = guest.As(user, password)
	}

	script := flags.Arg(0)

	if script == "-" {
		input, err := io.ReadAll(os.Stdin)

		if err != nil {
			return err
		}

		script = string(input)
	}

	result, err := guest.RunPS(script, *timeout)

	fmt.Fprint(os.Stdout, result.Stdout)
	fmt.Fprint(os.Stderr, result.Stderr)

	if err != nil {
		return err
	}

	if result.Code != 0 {
		return exitCode(result.Code)
	}

	return nil
}

func push(m *vm.Machine, args []string) error {
	return m.Guest.Push(args[0], args[1:]...)
}

func fetch(m *vm.Machine, args []string) error {
	content, err := m.Guest.Fetch(args[0])

	if err != nil {
		return err
	}

	_, err = os.Stdout.Write(content)

	return err
}

func attach(m *vm.Machine, args []string) error {
	var opts vm.DiskOpts

	flags := flag.NewFlagSet("attach", flag.ContinueOnError)

	flags.BoolVar(&opts.NVMe, "nvme", false, "an NVMe disk instead of USB storage")
	flags.BoolVar(&opts.Removable, "removable", false, "USB: the removable-media bit")
	flags.IntVar(&opts.Sector, "sector", 512, "logical sector size")
	flags.BoolVar(&opts.ReadOnly, "ro", false, "write-protected")

	if err := parseFlags(flags, args, 2); err != nil {
		return err
	}

	image, err := filepath.Abs(flags.Arg(1))

	if err != nil {
		return err
	}

	return m.Attach(flags.Arg(0), image, opts)
}

func detach(m *vm.Machine, args []string) error {
	return m.Detach(args[0])
}

func saveScreen(m *vm.Machine, args []string) error {
	path, err := filepath.Abs(args[0])

	if err != nil {
		return err
	}

	return m.QMP("screendump", qmp.Args{"filename": path, "format": "png"}, nil)
}

func runQMP(m *vm.Machine, args []string) error {
	var params qmp.Args

	if len(args) == 2 {
		if err := json.Unmarshal([]byte(args[1]), &params); err != nil {
			return usageError("arguments: " + err.Error())
		}
	}

	var result any

	if err := m.QMP(args[0], params, &result); err != nil {
		return err
	}

	text, err := json.MarshalIndent(result, "", "  ")

	fmt.Println(string(text))

	return err
}
