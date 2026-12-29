// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Programs that format, check or copy a whole volume rely on nobody else using it.

#include "habits.h"

#define TRIES 50 // Windows itself sometimes has files open

static HANDLE open_volume(DWORD share) {
    wchar_t name[] = L"\\\\.\\X:";

    name[4] = dir[0];

    return CreateFileW(name, GENERIC_READ | GENERIC_WRITE, share, NULL, OPEN_EXISTING, 0, NULL);
}

static bool control(HANDLE volume, DWORD code) {
    DWORD got;

    return DeviceIoControl(volume, code, NULL, 0, NULL, 0, &got, NULL);
}

static bool lock_in_time(HANDLE volume) {
    for (int i = 0; i < TRIES; i++) {
        if (control(volume, FSCTL_LOCK_VOLUME))
            return true;

        Sleep(100);
    }

    return false;
}

static void expect_refused_for_oneself(const char* when) {
    HANDLE volume = open_volume(0);

    if (volume != INVALID_HANDLE_VALUE) {
        report("the volume can be opened for oneself %s", when);
        CloseHandle(volume);
    } else if (GetLastError() != ERROR_SHARING_VIOLATION)
        report("opening the volume for oneself %s: error %lu", when, GetLastError());
}

void check_volume_for_oneself(void) {
    HANDLE file, volume;

    make_file(L"in use", "x");

    file = open_file(L"in use", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    expect_refused_for_oneself("while a file is open");
    CloseHandle(file);

    volume = open_volume(FILE_SHARE_READ | FILE_SHARE_WRITE);

    if (volume == INVALID_HANDLE_VALUE)
        report("opening the volume: error %lu", GetLastError());

    expect_refused_for_oneself("while another has it open");
    CloseHandle(volume);
}

void check_volume_locked_by_one(void) {
    HANDLE volume = open_volume(FILE_SHARE_READ | FILE_SHARE_WRITE);
    HANDLE other = open_volume(FILE_SHARE_READ | FILE_SHARE_WRITE);

    if (volume == INVALID_HANDLE_VALUE || other == INVALID_HANDLE_VALUE)
        report("opening the volume twice: error %lu", GetLastError());

    if (control(volume, FSCTL_LOCK_VOLUME)) {
        report("it can be locked while another has it open");

        if (control(other, FSCTL_LOCK_VOLUME))
            report("two have it locked");

        control(volume, FSCTL_UNLOCK_VOLUME);
    }

    CloseHandle(other);

    if (!lock_in_time(volume))
        report("locking it: error %lu", GetLastError());

    other = open_volume(FILE_SHARE_READ | FILE_SHARE_WRITE); // NTFS returns "not ready", and exFAT "access denied"

    if (other != INVALID_HANDLE_VALUE) {
        report("the volume can be opened while it's locked");
        CloseHandle(other);
    }

    if (!control(volume, FSCTL_UNLOCK_VOLUME))
        report("unlocking it: error %lu", GetLastError());

    other = open_volume(FILE_SHARE_READ | FILE_SHARE_WRITE);

    if (other == INVALID_HANDLE_VALUE)
        report("opening it when it's unlocked: error %lu", GetLastError());

    CloseHandle(other);
    CloseHandle(volume);
}
