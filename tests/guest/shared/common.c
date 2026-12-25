// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "shared.h"

void die(const char* what) {
    printf("FAIL %s: error %lu\n", what, GetLastError());
    exit(1);
}

uint32_t next_random(uint64_t* state) {
    *state ^= *state >> 12;
    *state ^= *state << 25;
    *state ^= *state >> 27;

    return (uint32_t)((*state * 2685821657736338717ULL) >> 32);
}

uint64_t mix(uint64_t n) {
    return n * 0x9E3779B97F4A7C15ULL;
}

static OVERLAPPED at_offset(uint64_t offset) {
    return (OVERLAPPED){ .Offset = (DWORD)offset, .OffsetHigh = (DWORD)(offset >> 32) };
}

void read_exactly(HANDLE h, uint64_t offset, void* buf, uint32_t size, const char* what) {
    OVERLAPPED o = at_offset(offset);
    DWORD got = 0;

    if (ReadFile(h, buf, size, &got, &o) && got == size)
        return;

    printf("(%lu bytes of %u at %llu)\n", got, size, (unsigned long long)offset);
    die(what);
}

void write_exactly(HANDLE h, uint64_t offset, const void* buf, uint32_t size, const char* what) {
    OVERLAPPED o = at_offset(offset);
    DWORD done = 0;

    if (WriteFile(h, buf, size, &done, &o) && done == size)
        return;

    printf("(%lu bytes of %u at %llu)\n", done, size, (unsigned long long)offset);
    die(what);
}

void set_size(HANDLE h, uint64_t size) {
    FILE_END_OF_FILE_INFO end = { .EndOfFile.QuadPart = (LONGLONG)size };

    if (!SetFileInformationByHandle(h, FileEndOfFileInfo, &end, sizeof(end)))
        die("changing a file's size");
}
