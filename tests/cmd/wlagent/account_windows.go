// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"fmt"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32          = windows.NewLazySystemDLL("advapi32.dll")
	userenv           = windows.NewLazySystemDLL("userenv.dll")
	logonUser         = advapi32.NewProc("LogonUserW")
	loadUserProfile   = userenv.NewProc("LoadUserProfileW")
	unloadUserProfile = userenv.NewProc("UnloadUserProfile")
)

// account is a user that processes can run as.
type account struct {
	token   windows.Token
	profile windows.Handle // the user's registry hive, if we loaded it
}

// profileInfo is PROFILEINFOW.
type profileInfo struct {
	size        uint32
	flags       uint32
	user        *uint16
	path        *uint16
	defaultPath *uint16
	server      *uint16
	policyPath  *uint16
	profile     windows.Handle
}

// logOn returns a token with all of user's rights but without a desktop. For administrators this is
// the elevated one.
func logOn(user, pass string) (*account, error) {
	name, err := windows.UTF16PtrFromString(user)

	if err != nil {
		return nil, err
	}

	token, err := createToken(name, pass)

	if err != nil {
		return nil, fmt.Errorf("logging %s on: %w", user, err)
	}

	const noUI = 1 // PI_NOUI
	info := profileInfo{flags: noUI, user: name}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, err := loadUserProfile.Call(uintptr(token), uintptr(unsafe.Pointer(&info)))

	if ok == 0 {
		token.Close()

		return nil, fmt.Errorf("loading the profile of %s: %w", user, err)
	}

	return &account{token: token, profile: info.profile}, nil
}

func createToken(user *uint16, pass string) (windows.Token, error) {
	const (
		interactive = 2
		batch       = 4 // only allowed for administrators, for whom this returns the elevated token
	)

	password, err := windows.UTF16PtrFromString(pass)

	if err != nil {
		return 0, err
	}

	domain, _ := windows.UTF16PtrFromString(".")

	for _, kind := range []uintptr{batch, interactive} {
		var token windows.Token
		var ok uintptr

		ok, _, err = logonUser.Call(uintptr(unsafe.Pointer(user)), uintptr(unsafe.Pointer(domain)),
			uintptr(unsafe.Pointer(password)), kind, 0, uintptr(unsafe.Pointer(&token)))

		if ok != 0 {
			return token, nil
		}
	}

	return 0, err
}

// getDesktopUser returns an elevated token for the user logged on at the console, in their session.
func getDesktopUser() (*account, error) {
	var token windows.Token

	if err := windows.WTSQueryUserToken(windows.WTSGetActiveConsoleSessionId(), &token); err != nil {
		return nil, fmt.Errorf("nobody is logged on at the console: %w", err)
	}

	elevated, err := token.GetLinkedToken()

	if err != nil { // this wasn't a restricted token
		return &account{token: token}, nil
	}

	token.Close()

	return &account{token: elevated}, nil
}

func (a *account) close() {
	if a.profile != 0 {
		_, _, _ = unloadUserProfile.Call(uintptr(a.token), uintptr(a.profile))
	}

	a.token.Close()
}

// createEnv returns the user's current environment, with the values in more added to it.
func (a *account) createEnv(more map[string]string) ([]string, error) {
	env, err := a.token.Environ(false)

	if err != nil {
		return nil, err
	}

	for name, value := range more {
		env = slices.DeleteFunc(env, func(variable string) bool {
			old, _, _ := strings.Cut(variable, "=")

			return strings.EqualFold(old, name)
		})

		env = append(env, name+"="+value)
	}

	slices.SortFunc(env, func(a, b string) int { return strings.Compare(strings.ToUpper(a), strings.ToUpper(b)) })

	return env, nil
}
