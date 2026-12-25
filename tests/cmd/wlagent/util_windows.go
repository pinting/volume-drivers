// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

func ptr[T any](p *T) unsafe.Pointer {
	return unsafe.Pointer(p)
}

func sizeof[T any](v T) uintptr {
	return unsafe.Sizeof(v)
}

var (
	advapi32          = windows.NewLazySystemDLL("advapi32.dll")
	userenv           = windows.NewLazySystemDLL("userenv.dll")
	logonUser         = advapi32.NewProc("LogonUserW")
	loadUserProfile   = userenv.NewProc("LoadUserProfileW")
	unloadUserProfile = userenv.NewProc("UnloadUserProfile")
)

// account is a user a process runs as.
type account struct {
	token   windows.Token
	profile windows.Handle // the user's part of the registry, if this loaded it
}

func (a *account) close() {
	if a.profile != 0 {
		_, _, _ = unloadUserProfile.Call(uintptr(a.token), uintptr(a.profile))
	}

	a.token.Close()
}

// logOn returns user's full rights, an administrator's elevated ones, without a desktop.
func logOn(user, pass string) (*account, error) {
	const (
		interactive = 2
		batch       = 4 // only administrators may; it gives them the elevated token
	)

	u, err := windows.UTF16PtrFromString(user)

	if err != nil {
		return nil, err
	}

	p, err := windows.UTF16PtrFromString(pass)

	if err != nil {
		return nil, err
	}

	domain, _ := windows.UTF16PtrFromString(".")
	var a account

	for _, kind := range []uintptr{batch, interactive} {
		var ok uintptr
		ok, _, err = logonUser.Call(uintptr(ptr(u)), uintptr(ptr(domain)), uintptr(ptr(p)), kind, 0, uintptr(ptr(&a.token)))

		if ok != 0 {
			err = nil

			break
		}
	}

	if err != nil {
		return nil, fmt.Errorf("logging %s on: %w", user, err)
	}

	info := struct {
		size, flags                         uint32
		user, path, def, server, policyPath *uint16
		profile                             windows.Handle
	}{flags: 1 /* PI_NOUI */, user: u}

	info.size = uint32(sizeof(info))

	if ok, _, err := loadUserProfile.Call(uintptr(a.token), uintptr(ptr(&info))); ok == 0 {
		a.close()

		return nil, fmt.Errorf("loading the profile of %s: %w", user, err)
	}

	a.profile = info.profile

	return &a, nil
}

// desktopUser returns the elevated rights of the user who is logged on at the console, in that session.
func desktopUser() (*account, error) {
	session := windows.WTSGetActiveConsoleSessionId()
	var t windows.Token

	if err := windows.WTSQueryUserToken(session, &t); err != nil {
		return nil, fmt.Errorf("nobody is logged on at the console: %w", err)
	}

	if full, err := t.GetLinkedToken(); err == nil { // (none: the token isn't a restricted one)
		t.Close()

		t = full
	}

	return &account{token: t}, nil
}
