// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks that invalid pointers result in an error rather than a crash, and that nothing gets
// written there.

#include "habits.h"

void check_wild_pointers(void) {
    static const uintptr_t addr[] = { 0x10, 0x7FFF00000000, 0xFFFFF78000000000, 0xFFFF800000000000,
                                      0xFFFFFFFFFFFFF000 };

    FILE_ALLOCATED_RANGE_BUFFER q = { .Length.QuadPart = MB };
    STARTING_VCN_INPUT_BUFFER vcn = { 0 };
    char out[512];
    DWORD n;
    HANDLE h;

    make_file(L"wild", "0123456789");

    h = open_file(L"wild", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    for (size_t i = 0; i < ARRAYSIZE(addr); i++) {
        void* p = (void*)addr[i];

        if (DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, &q, sizeof(q), p, 4096, &n, NULL))
            report("the ranges were written to %p", p);

        if (DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, p, sizeof(q), out, sizeof(out), &n, NULL))
            report("a question was read from %p", p);

        if (DeviceIoControl(h, FSCTL_GET_RETRIEVAL_POINTERS, &vcn, sizeof(vcn), p, 4096, &n, NULL))
            report("the extents were written to %p", p);

        if (DeviceIoControl(h, FSCTL_GET_RETRIEVAL_POINTERS, p, sizeof(vcn), out, sizeof(out), &n, NULL))
            report("a VCN was read from %p", p);
    }

    CloseHandle(h);
}

// Requests that have to wait, with an invalid buffer. The driver has to notice this before queuing
// them.
void check_wild_pointers_that_wait(void) {
    char* gone = VirtualAlloc(NULL, 1 << 16, MEM_RESERVE | MEM_COMMIT, PAGE_READWRITE);
    char* block = VirtualAlloc(NULL, 1 << 16, MEM_RESERVE | MEM_COMMIT, PAGE_READWRITE);
    HANDLE event = CreateEventW(NULL, TRUE, FALSE, NULL), h;

    h = open_file(L"waited for", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    for (int i = 0; i < 16; i++)
        write_at(h, (uint64_t)i << 16, block, 1 << 16);

    CloseHandle(h);
    VirtualFree(gone, 0, MEM_RELEASE);

    for (int unbuffered = 0; unbuffered < 2; unbuffered++) {
        h = open_file(L"waited for", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING,
                      FILE_FLAG_OVERLAPPED | (unbuffered ? FILE_FLAG_NO_BUFFERING : 0));

        for (int i = 0; i < 64; i++) {
            OVERLAPPED o = { .Offset = (DWORD)(i / 4) << 16, .hEvent = event };
            BOOL ok = i & 1 ? WriteFile(h, gone, 1 << 16, NULL, &o) : ReadFile(h, gone, 1 << 16, NULL, &o);
            DWORD n;

            if (ok || (GetLastError() == ERROR_IO_PENDING && GetOverlappedResult(h, &o, &n, TRUE)))
                report("a %s with no buffer worked", i & 1 ? "write" : "read");
        }

        CloseHandle(h);
    }

    VirtualFree(block, 0, MEM_RELEASE);
    CloseHandle(event);
    DeleteFileW(get_path(L"waited for"));
}
