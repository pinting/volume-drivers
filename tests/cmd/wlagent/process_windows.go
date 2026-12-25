// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"encoding/base64"
	"os"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"volume-drivers.test/internal/runtime/agent"
)

// process is a process with everything it started.
type process struct {
	pid    int
	handle windows.Handle
	job    windows.Handle
	who    *account

	stdin          *os.File // nil if it has none
	stdout, stderr *os.File
}

// ps is how PowerShell is started: it reads the script from its standard input, in base64, so neither its
// length nor its characters matter.
var ps = "powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " +
	agent.EncodedCommand("$s = [Console]::In.ReadToEnd(); "+
		"Invoke-Expression ([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($s.Trim())))")

func psInput(script string) []byte {
	return []byte(base64.StdEncoding.EncodeToString([]byte("$ProgressPreference='SilentlyContinue'\n"+script)) + "\r\n")
}

// environment is the user's environment as it is now, with more on top.
func (a *account) environment(more map[string]string) ([]string, error) {
	env, err := a.token.Environ(false)

	if err != nil {
		return nil, err
	}

	for name, value := range more {
		env = slices.DeleteFunc(env, func(e string) bool {
			k, _, _ := strings.Cut(e, "=")

			return strings.EqualFold(k, name)
		})

		env = append(env, name+"="+value)
	}

	slices.SortFunc(env, func(a, b string) int { return strings.Compare(strings.ToUpper(a), strings.ToUpper(b)) })

	return env, nil
}

type pipe struct{ ours, theirs *os.File }

// start starts a command line as who, which the process owns from then on. piped: with its standard
// input and output connected to it.
func start(who *account, command string, env []string, desktop, piped bool) (p *process, err error) {
	p = &process{who: who}

	defer func() {
		if err != nil {
			p.close()
		}
	}()

	if p.job, err = windows.CreateJobObject(nil, nil); err != nil {
		return nil, err
	}

	const jobList = 0x2000d // PROC_THREAD_ATTRIBUTE_JOB_LIST
	attrs, err := windows.NewProcThreadAttributeList(2)

	if err != nil {
		return nil, err
	}

	defer attrs.Delete()

	if err = attrs.Update(jobList, unsafe.Pointer(&p.job), unsafe.Sizeof(p.job)); err != nil {
		return nil, err
	}

	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT)

	if desktop {
		si.Desktop, _ = windows.UTF16PtrFromString(`winsta0\default`)
		flags |= windows.CREATE_NEW_CONSOLE
	} else {
		flags |= windows.CREATE_NO_WINDOW
	}

	var handles []windows.Handle

	if piped {
		var in, out, errs pipe

		for _, x := range []*pipe{&in, &out, &errs} {
			var r, w *os.File

			if r, w, err = os.Pipe(); err != nil {
				return nil, err
			}

			if x == &in {
				r, w = w, r
			}

			x.ours, x.theirs = r, w

			defer x.theirs.Close()

			if err = windows.SetHandleInformation(windows.Handle(x.theirs.Fd()), windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
				return nil, err
			}

			handles = append(handles, windows.Handle(x.theirs.Fd()))
		}

		p.stdin, p.stdout, p.stderr = in.ours, out.ours, errs.ours
		si.StdInput, si.StdOutput, si.StdErr = handles[0], handles[1], handles[2]
		si.Flags |= windows.STARTF_USESTDHANDLES

		// (only these: another process that is started at the same moment mustn't get them)
		if err = attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
			return nil, err
		}
	}

	line, err := windows.UTF16PtrFromString(command)

	if err != nil {
		return nil, err
	}

	dir, _ := windows.UTF16PtrFromString(`C:\`)
	var pi windows.ProcessInformation

	if err = windows.CreateProcessAsUser(who.token, nil, line, nil, nil, piped, flags, envBlock(env), dir, &si.StartupInfo, &pi); err != nil {
		return nil, err
	}

	windows.CloseHandle(pi.Thread)

	p.pid, p.handle = int(pi.ProcessId), pi.Process

	return p, nil
}

func envBlock(env []string) *uint16 {
	var b []uint16

	for _, e := range env {
		if u, err := windows.UTF16FromString(e); err == nil {
			b = append(b, u...)
		}
	}

	b = append(b, 0)

	if len(b) == 1 {
		b = append(b, 0)
	}

	return &b[0]
}

// wait waits until the process has ended; the exit code counts only if it has.
func (p *process) wait(ms uint32) (ended bool, code int) {
	if ev, err := windows.WaitForSingleObject(p.handle, ms); err != nil || ev != windows.WAIT_OBJECT_0 {
		return false, 0
	}

	var c uint32
	_ = windows.GetExitCodeProcess(p.handle, &c)

	return true, int(int32(c))
}

// kill ends the process and all that it started.
func (p *process) kill() {
	_ = windows.TerminateJobObject(p.job, 1)
}

// close lets go of the process; it goes on if it hasn't ended.
func (p *process) close() {
	for _, f := range []*os.File{p.stdin, p.stdout, p.stderr} {
		if f != nil {
			f.Close()
		}
	}

	for _, h := range []windows.Handle{p.handle, p.job} {
		if h != 0 {
			windows.CloseHandle(h)
		}
	}

	p.who.close()
}
