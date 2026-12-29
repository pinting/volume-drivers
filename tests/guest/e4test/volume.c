// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Commands for the volume itself.

#include "e4test.h"

int run_large(int argc, wchar_t** argv) {
    const DWORD size = 1 << 20;
    ULARGE_INTEGER available, total, free_bytes;
    uint8_t* pattern = malloc(size);
    wchar_t path[PATH_SIZE];
    HANDLE h;

    if (!GetDiskFreeSpaceExW(argv[0], &available, &total, &free_bytes))
        die("GetDiskFreeSpaceExW");

    if (total.QuadPart <= 16ULL << 40)
        fail("volume size %llu <= 16 TiB", (unsigned long long)total.QuadPart);

    h = open_file(join(path, argv[0], L"win_large.bin"), GENERIC_READ | GENERIC_WRITE, 0, CREATE_ALWAYS, 0);

    fill_pattern(pattern, size, 1313);
    write_at(h, 0, pattern, size, "write win_large.bin");
    FlushFileBuffers(h);
    expect_at(h, 0, pattern, size, "win_large.bin");
    CloseHandle(h);
    free(pattern);
    printf("LARGE_OK total=%llu free=%llu\n", (unsigned long long)total.QuadPart,
           (unsigned long long)free_bytes.QuadPart);

    return 0;
}

static HANDLE open_volume(const wchar_t* letter) {
    wchar_t path[8];

    swprintf(path, 8, L"\\\\.\\%lc:", letter[0]);

    return open_file(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, OPEN_EXISTING, 0);
}

// Other programs might have files open briefly, so this keeps trying for ten seconds.
static bool lock_volume(HANDLE volume) {
    DWORD ret;

    for (int i = 0; i < 20; i++) {
        if (DeviceIoControl(volume, FSCTL_LOCK_VOLUME, NULL, 0, NULL, 0, &ret, NULL))
            return true;

        Sleep(500);
    }

    return false;
}

static void dismount(HANDLE volume) {
    DWORD ret;

    if (!DeviceIoControl(volume, FSCTL_DISMOUNT_VOLUME, NULL, 0, NULL, 0, &ret, NULL))
        die("FSCTL_DISMOUNT_VOLUME");
}

static DWORD run_program(wchar_t* command_line) {
    STARTUPINFOW startup = { .cb = sizeof(startup) };
    PROCESS_INFORMATION process;
    DWORD exit_code = 1;

    if (!CreateProcessW(NULL, command_line, NULL, NULL, FALSE, 0, NULL, NULL, &startup, &process))
        die("CreateProcess");

    WaitForSingleObject(process.hProcess, 60000);
    GetExitCodeProcess(process.hProcess, &exit_code);
    CloseHandle(process.hProcess);
    CloseHandle(process.hThread);

    return exit_code;
}

int run_offline(int argc, wchar_t** argv) {
    HANDLE volume = open_volume(argv[0]);
    wchar_t command_line[256];
    DWORD exit_code;

    lock_volume(volume); // dismounting works without the lock as well
    dismount(volume);

    // Keep the volume's handle open during this, so that it doesn't get mounted again.
    swprintf(command_line, 256, L"powershell.exe -NoProfile -Command \"Set-Disk -Number %d -IsOffline $true\"",
             _wtoi(argv[1]));

    exit_code = run_program(command_line);

    CloseHandle(volume);

    if (exit_code != 0)
        fail("Set-Disk offline exit=%lu", exit_code);

    printf("OFFLINE_OK\n");

    return 0;
}

int run_rawwrite(int argc, wchar_t** argv) {
    const DWORD size = 1 << 20;
    uint8_t* buf = VirtualAlloc(NULL, size, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    uint8_t* got = VirtualAlloc(NULL, size, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    HANDLE volume = open_volume(argv[0]);

    if (!buf || !got)
        die("VirtualAlloc");

    memset(buf, 0x5A, size);

    if (!lock_volume(volume))
        die("FSCTL_LOCK_VOLUME");

    Sleep(2000);
    write_at(volume, 0, buf, size, "write to the volume");
    Sleep(3000); // enough time for a commit
    read_at(volume, 0, got, size, "read from the volume");

    if (memcmp(buf, got, size))
        fail("the volume changed under the lock");

    if (argc >= 2 && !wcscmp(argv[1], L"dismount"))
        dismount(volume);

    CloseHandle(volume);
    Sleep(2000);
    printf("RAW_OK\n");

    return 0;
}
