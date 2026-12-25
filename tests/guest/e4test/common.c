// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "e4test.h"

void fail(const char* format, ...) {
    va_list args;

    va_start(args, format);
    fprintf(stderr, "FAIL ");
    vfprintf(stderr, format, args);
    fprintf(stderr, "\n");
    va_end(args);
    exit(2);
}

void die(const char* what) {
    fail("%s: win32=%lu", what, GetLastError());
}

void check(NTSTATUS status, const char* what) {
    if (status < 0)
        fail("%s: ntstatus=0x%08lx", what, (unsigned long)status);
}

const wchar_t* join(wchar_t* path, const wchar_t* dir, const wchar_t* name) {
    swprintf(path, PATH_SIZE, L"%ls\\%ls", dir, name);

    return path;
}

HANDLE open_file(const wchar_t* path, DWORD access, DWORD share, DWORD disposition, DWORD flags) {
    HANDLE h = CreateFileW(path, access, share, NULL, disposition, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        fail("open %ls: win32=%lu", path, GetLastError());

    return h;
}

void write_at(HANDLE h, uint64_t offset, const void* buf, DWORD len, const char* what) {
    LARGE_INTEGER at = { .QuadPart = (LONGLONG)offset };
    DWORD done = 0;

    if (!SetFilePointerEx(h, at, NULL, FILE_BEGIN) || !WriteFile(h, buf, len, &done, NULL) || done != len)
        die(what);
}

void read_at(HANDLE h, uint64_t offset, void* buf, DWORD len, const char* what) {
    LARGE_INTEGER at = { .QuadPart = (LONGLONG)offset };
    DWORD done = 0;

    if (!SetFilePointerEx(h, at, NULL, FILE_BEGIN) || !ReadFile(h, buf, len, &done, NULL) || done != len)
        die(what);
}

void write_text(const wchar_t* path, const char* text, DWORD flags) {
    HANDLE h = open_file(path, GENERIC_WRITE, 0, CREATE_ALWAYS, flags);

    write_at(h, 0, text, (DWORD)strlen(text), "writing a small file");
    CloseHandle(h);
}

void expect_text(const wchar_t* path, const char* want, DWORD flags) {
    HANDLE h = open_file(path, GENERIC_READ, FILE_SHARE_READ, OPEN_EXISTING, flags);
    char buf[256] = { 0 };
    DWORD got = 0;

    if (!ReadFile(h, buf, sizeof(buf) - 1, &got, NULL))
        fail("read %ls: win32=%lu", path, GetLastError());

    CloseHandle(h);

    if (strcmp(buf, want))
        fail("content %ls: got %s want %s", path, buf, want);
}

void expect_at(HANDLE h, uint64_t offset, const void* want, DWORD len, const char* what) {
    const uint8_t* bytes = want;
    uint8_t* got = malloc(len);

    read_at(h, offset, got, len, what);

    for (DWORD i = 0; i < len; i++)
        if (got[i] != bytes[i])
            fail("%s: at %llu there is %02x, not %02x", what, (unsigned long long)(offset + i), got[i], bytes[i]);

    free(got);
}

uint64_t draw(uint64_t* state) {
    *state ^= *state >> 12;
    *state ^= *state << 25;
    *state ^= *state >> 27;

    return *state * 0x2545F4914F6CDD1DULL;
}

void fill_pattern(uint8_t* buf, size_t len, uint64_t seed) {
    uint64_t state = seed * 0x9E3779B97F4A7C15ULL + 1;

    for (size_t i = 0; i < len; i++)
        buf[i] = (uint8_t)(draw(&state) >> 56);
}
