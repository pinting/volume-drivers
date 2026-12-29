// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Requests that read and write files and change their size.

#include "pool.h"

void write_small(int i) {
    HANDLE h = open_rw(L"small");
    DWORD n;

    WriteFile(h, buf, 100 + i % 50, &n, NULL);
    close(h);
}

void write_large(int i) {
    HANDLE h = open_rw(L"large");
    DWORD n;

    WriteFile(h, buf, sizeof(buf), &n, NULL);
    close(h);
}

void write_flushed(int i) {
    HANDLE h = open_rw(L"flushed");
    DWORD n;

    WriteFile(h, buf, 5000, &n, NULL);
    FlushFileBuffers(h);
    close(h);
}

void use_unbuffered(int i) {
    static _Alignas(4096) char b[8192];
    HANDLE h = open_file(L"unbuffered", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_ALWAYS,
                         FILE_FLAG_NO_BUFFERING | FILE_FLAG_WRITE_THROUGH);

    DWORD n;

    WriteFile(h, b, sizeof(b), &n, NULL);
    SetFilePointer(h, 0, NULL, FILE_BEGIN);
    ReadFile(h, b, sizeof(b), &n, NULL);
    ReadFile(h, b, sizeof(b), &n, NULL); // beyond the end
    close(h);
}

void read_small(int i) {
    HANDLE h = open_rw(L"a");
    char b[64];
    DWORD n;

    ReadFile(h, b, sizeof(b), &n, NULL);
    close(h);
}

void read_overlapped(int i) {
    HANDLE h = open_file(L"large", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_OVERLAPPED);
    HANDLE e = CreateEventW(NULL, TRUE, FALSE, NULL);

    OVERLAPPED ov = { .hEvent = e };
    DWORD n;

    if (!ReadFile(h, buf, 4096, NULL, &ov) && GetLastError() == ERROR_IO_PENDING)
        GetOverlappedResult(h, &ov, &n, TRUE);

    CloseHandle(e);
    close(h);
}

// Reads a file that spans several stripes of an array. This is done twice, as we alternate between
// the copies, so that some of the reads go to each disk.
void read_from_disk(int i) {
    static _Alignas(4096) char b[65536];
    HANDLE h = open_file(L"on disk", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING);

    for (int round = 0; round < 2; round++) {
        DWORD n;

        SetFilePointer(h, 0, NULL, FILE_BEGIN);

        for (int piece = 0; piece < ON_DISK_PIECES; piece++) {
            if (!ReadFile(h, b, sizeof(b), &n, NULL) || n != sizeof(b))
                fail("reading", piece);
            else if (b[0] != 'a' + piece || memcmp(b, b + 1, sizeof(b) - 1))
                fail("wrong data in", piece);
        }
    }

    close(h);
}

void resize(int i) {
    HANDLE h = open_rw(L"sized");

    SetFilePointer(h, (i % 3) * 70000, NULL, FILE_BEGIN);
    SetEndOfFile(h);
    close(h);
}

void allocate(int i) {
    HANDLE h = open_rw(L"allocated");
    FILE_ALLOCATION_INFO a = { .AllocationSize.QuadPart = (i % 3) * 100000 };

    SetFileInformationByHandle(h, FileAllocationInfo, &a, sizeof(a));
    close(h);
}

void map(int i) {
    HANDLE h = open_rw(L"mapped"), m = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 65536, NULL);
    char* p = m ? MapViewOfFile(m, FILE_MAP_WRITE, 0, 0, 0) : NULL;

    if (p) {
        p[i % 65536] = (char)i;

        UnmapViewOfFile(p);
    }

    if (m)
        CloseHandle(m);

    close(h);
}

void use_sparse_file(int i) {
    HANDLE h = open_rw(L"sparse");
    FILE_ZERO_DATA_INFORMATION z = { .FileOffset.QuadPart = 0, .BeyondFinalZero.QuadPart = 65536 };
    FILE_ALLOCATED_RANGE_BUFFER q = { .Length.QuadPart = 1 << 20 }, r[8];
    STARTING_VCN_INPUT_BUFFER s = { 0 };
    DWORD n;

    DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &n, NULL);
    WriteFile(h, buf, sizeof(buf), &n, NULL);
    DeviceIoControl(h, FSCTL_SET_ZERO_DATA, &z, sizeof(z), NULL, 0, &n, NULL);
    DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, &q, sizeof(q), r, sizeof(r), &n, NULL);
    DeviceIoControl(h, FSCTL_GET_RETRIEVAL_POINTERS, &s, sizeof(s), buf, 4096, &n, NULL);
    close(h);
}

void compress(int i) {
    HANDLE h = open_rw(L"compressed");
    USHORT c = i % 2 ? COMPRESSION_FORMAT_DEFAULT : COMPRESSION_FORMAT_NONE;
    DWORD n;

    DeviceIoControl(h, FSCTL_SET_COMPRESSION, &c, sizeof(c), NULL, 0, &n, NULL);
    memset(buf, 'c', 20000);
    WriteFile(h, buf, 20000, &n, NULL);
    FlushFileBuffers(h);
    close(h);
}

void clone(int i) {
    HANDLE s = open_rw(L"large"), h = open_rw(L"clone");
    DUPLICATE_EXTENTS_DATA d = { .FileHandle = s, .ByteCount.QuadPart = 65536 };
    DWORD n;

    SetFilePointer(h, 65536, NULL, FILE_BEGIN);
    SetEndOfFile(h);
    DeviceIoControl(h, FSCTL_DUPLICATE_EXTENTS_TO_FILE, &d, sizeof(d), NULL, 0, &n, NULL);
    close(h);
    close(s);
}
