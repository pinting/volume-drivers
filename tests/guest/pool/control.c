// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Requests for locks, notifications and control codes.

#include "pool.h"

void lock_bytes(int i) {
    HANDLE h = open_rw(L"a"), h2 = open_rw(L"a");
    DWORD n;

    LockFile(h, 0, 0, 10, 0);
    LockFile(h2, 5, 0, 10, 0); // refused
    WriteFile(h2, buf, 5, &n, NULL); // refused
    LockFile(h, 100, 0, 10, 0);
    UnlockFile(h, 0, 0, 10, 0);
    close(h2);
    close(h); // while there's still a lock
}

void request_oplock(int i) {
    static const DWORD kinds[] = {
        FSCTL_REQUEST_BATCH_OPLOCK, FSCTL_REQUEST_OPLOCK_LEVEL_1, FSCTL_REQUEST_OPLOCK_LEVEL_2,
        FSCTL_REQUEST_FILTER_OPLOCK,
    };

    HANDLE h = open_file(L"oplock", GENERIC_READ, SHARE_ALL, OPEN_ALWAYS, FILE_FLAG_OVERLAPPED);
    HANDLE e = CreateEventW(NULL, TRUE, FALSE, NULL);

    OVERLAPPED ov = { .hEvent = e };

    if (!DeviceIoControl(h, kinds[i % 4], NULL, 0, NULL, 0, NULL, &ov) && GetLastError() == ERROR_IO_PENDING) {
        if (i % 3 == 0)
            CancelIo(h);

        close(h);
        WaitForSingleObject(e, 5000);
    } else
        close(h);

    CloseHandle(e);
}

void watch_folder(int i) {
    HANDLE h = open_file(L"folder", GENERIC_READ, SHARE_ALL, OPEN_EXISTING,
                         FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OVERLAPPED);
    HANDLE e = CreateEventW(NULL, TRUE, FALSE, NULL);
    OVERLAPPED ov = { .hEvent = e };
    static DWORD b[1024];

    if (ReadDirectoryChangesW(h, b, sizeof(b), i % 2, FILE_NOTIFY_CHANGE_FILE_NAME, NULL, &ov, NULL)) {
        if (i % 3 == 0)
            CancelIo(h);
        else if (i % 3 == 1) {
            close(open_rw(L"folder\\noted"));
            DeleteFileW(get_path(L"folder\\noted"));
        }
    }

    close(h);
    WaitForSingleObject(e, 5000);
    CloseHandle(e);
}

// Sends all filesystem control codes without the data that they need.
void send_controls(int i) {
    HANDLE h = open_rw(L"a");
    DWORD n;

    for (DWORD f = 0; f < 256; f++) {
        DWORD code = CTL_CODE(FILE_DEVICE_FILE_SYSTEM, f, METHOD_BUFFERED, FILE_ANY_ACCESS);

        // skip oplocks, which would wait, and those for volumes
        if (f <= 8 || f == 21 || f == 144)
            continue;

        DeviceIoControl(h, code, NULL, 0, NULL, 0, &n, NULL);
    }

    close(h);
}

void use_volume(int i) {
    HANDLE v = CreateFileW(volume, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);
    DWORD n;

    ReadFile(v, buf, 4096, &n, NULL);
    DeviceIoControl(v, FSCTL_IS_VOLUME_MOUNTED, NULL, 0, NULL, 0, &n, NULL);
    DeviceIoControl(v, FSCTL_LOCK_VOLUME, NULL, 0, NULL, 0, &n, NULL); // this fails, as our directory is open
    DeviceIoControl(v, IOCTL_DISK_GET_LENGTH_INFO, NULL, 0, buf, 64, &n, NULL);
    DeviceIoControl(v, 0x2d1400, buf, 12, buf + 64, 1024, &n, NULL);
    close(v);
}

void flush_volume(int i) {
    HANDLE v = CreateFileW(volume, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    // this is slow
    if (i % 10 == 0) {
        close(open_rw(i % 20 ? L"flushed 1" : L"flushed 2"));
        FlushFileBuffers(v);
    }

    close(v);
}
