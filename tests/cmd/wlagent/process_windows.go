// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// process is a process with everything it started.
type process struct {
	pid    int
	handle windows.Handle
	job    windows.Handle
	who    *account
	stdin  *os.File // nil if it has none; so are the others
	stdout *os.File
	stderr *os.File
}

// start starts a command line as who, which the process owns from then on. piped: with its standard
// input and output connected to it.
func start(who *account, command string, env []string, desktop, piped bool) (*process, error) {
	p := &process{who: who}

	if err := p.create(command, env, desktop, piped); err != nil {
		p.close()

		return nil, err
	}

	return p, nil
}

func (p *process) create(command string, env []string, desktop, piped bool) error {
	job, err := windows.CreateJobObject(nil, nil)

	if err != nil {
		return err
	}

	p.job = job
	attrs, err := windows.NewProcThreadAttributeList(2)

	if err != nil {
		return err
	}

	defer attrs.Delete()

	const jobList = 0x2000d // PROC_THREAD_ATTRIBUTE_JOB_LIST

	if err := attrs.Update(jobList, unsafe.Pointer(&p.job), unsafe.Sizeof(p.job)); err != nil {
		return err
	}

	info := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	info.Cb = uint32(unsafe.Sizeof(info))
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT)

	if desktop {
		info.Desktop, _ = windows.UTF16PtrFromString(`winsta0\default`)
		flags |= windows.CREATE_NEW_CONSOLE
	} else {
		flags |= windows.CREATE_NO_WINDOW
	}

	if piped {
		theirs, err := p.connect(&info, attrs)

		defer closeAll(theirs)

		if err != nil {
			return err
		}
	}

	line, err := windows.UTF16PtrFromString(command)

	if err != nil {
		return err
	}

	dir, _ := windows.UTF16PtrFromString(`C:\`)
	var created windows.ProcessInformation

	if err := windows.CreateProcessAsUser(p.who.token, nil, line, nil, nil, piped, flags,
		createEnvBlock(env), dir, &info.StartupInfo, &created); err != nil {
		return err
	}

	windows.CloseHandle(created.Thread)

	p.pid = int(created.ProcessId)
	p.handle = created.Process

	return nil
}

// connect makes the pipes of the standard input and output. It returns the process' ends, also with an error.
func (p *process) connect(info *windows.StartupInfoEx, attrs *windows.ProcThreadAttributeListContainer) ([]*os.File, error) {
	var theirs []*os.File
	var handles []windows.Handle

	for _, ours := range []**os.File{&p.stdin, &p.stdout, &p.stderr} {
		reader, writer, err := os.Pipe()

		if err != nil {
			return theirs, err
		}

		*ours = reader
		their := writer

		if ours == &p.stdin {
			*ours, their = writer, reader
		}

		theirs = append(theirs, their)
		handle := windows.Handle(their.Fd())
		handles = append(handles, handle)

		if err := windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return theirs, err
		}
	}

	info.StdInput, info.StdOutput, info.StdErr = handles[0], handles[1], handles[2]
	info.Flags |= windows.STARTF_USESTDHANDLES

	// (only these: another process that is started at the same moment mustn't get them)
	return theirs, attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]),
		uintptr(len(handles))*unsafe.Sizeof(handles[0]))
}

func closeAll(files []*os.File) {
	for _, file := range files {
		if file != nil {
			file.Close()
		}
	}
}

func createEnvBlock(env []string) *uint16 {
	var block []uint16

	for _, variable := range env {
		if text, err := windows.UTF16FromString(variable); err == nil {
			block = append(block, text...)
		}
	}

	if block == nil {
		block = []uint16{0}
	}

	return &append(block, 0)[0]
}

// feed writes all of the standard input.
func (p *process) feed(input []byte) {
	_, _ = p.stdin.Write(input)

	p.stdin.Close()
}

// wait waits until the process has ended. It returns whether it has, and only then the exit code.
func (p *process) wait(milliseconds uint32) (bool, int) {
	event, err := windows.WaitForSingleObject(p.handle, milliseconds)

	if err != nil || event != windows.WAIT_OBJECT_0 {
		return false, 0
	}

	var code uint32
	_ = windows.GetExitCodeProcess(p.handle, &code)

	return true, int(int32(code))
}

// kill ends the process and all that it started.
func (p *process) kill() {
	_ = windows.TerminateJobObject(p.job, 1)
}

// close lets go of the process; it goes on if it hasn't ended.
func (p *process) close() {
	closeAll([]*os.File{p.stdin, p.stdout, p.stderr})

	for _, handle := range []windows.Handle{p.handle, p.job} {
		if handle != 0 {
			windows.CloseHandle(handle)
		}
	}

	p.who.close()
}
