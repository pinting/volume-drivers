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

// Writes past the end from a buffer of which only the first page can be read. They fail, and the
// file must not have grown, neither for its other users nor after the handles are closed.
void check_size_after_a_failed_write(void) {
    static const DWORD from[] = { 5000, 4096, 100, 200000 };
    char* half = VirtualAlloc(NULL, 2 * 4096, MEM_RESERVE | MEM_COMMIT, PAGE_READWRITE);
    char text[5000];
    LARGE_INTEGER size;
    DWORD old, n;
    HANDLE h;

    memset(text, 'a', sizeof(text));
    memset(half, 'b', 2 * 4096);
    VirtualProtect(half + 4096, 4096, PAGE_NOACCESS, &old);

    // Windows handles the first write to a file differently from later ones
    h = open_file(L"half written", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    if (WriteFile(h, half, 2 * 4096, &n, NULL))
        report("the first write from half a buffer worked");

    if (!GetFileSizeEx(h, &size) || size.QuadPart != 0)
        report("after a failed first write the file has %lld bytes", size.QuadPart);

    CloseHandle(h);

    for (size_t i = 0; i < ARRAYSIZE(from); i++) {
        OVERLAPPED o = { .Offset = from[i] };
        LONGLONG gap = from[i] > sizeof(text) ? from[i] : 0; // NTFS keeps the zeros it has put before the data

        h = open_file(L"half written", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);
        write_at(h, 0, text, sizeof(text));

        if (WriteFile(h, half, 2 * 4096, &n, &o))
            report("a write at %lu from half a buffer worked", from[i]);

        if (!GetFileSizeEx(h, &size) || (size.QuadPart != sizeof(text) && size.QuadPart != gap))
            report("after a failed write at %lu the file has %lld bytes", from[i], size.QuadPart);

        // whatever is written next has to follow the old end
        write_at(h, sizeof(text), "end", 3);

        if (!has_at(h, sizeof(text), "end", 3) || !has_at(h, 0, text, 100))
            report("the file has something else after a failed write at %lu", from[i]);

        CloseHandle(h);

        h = open_file(L"half written", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

        if (!GetFileSizeEx(h, &size) || (size.QuadPart != sizeof(text) + 3 && size.QuadPart != gap))
            report("opened again after a failed write at %lu, the file has %lld bytes", from[i], size.QuadPart);

        CloseHandle(h);
    }

    VirtualFree(half, 0, MEM_RELEASE);
    DeleteFileW(get_path(L"half written"));
}
