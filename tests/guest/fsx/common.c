// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "fsx.h"
#include "../rng.h"

void (*on_failure)(void);
static uint64_t last_offset, last_length; // of the last write, for failure reports

void die(const char* what) {
    printf("FAIL %s: error %lu (last write at %llu+%llu)\n", what, GetLastError(), (unsigned long long)last_offset,
           (unsigned long long)last_length);

    if (on_failure)
        on_failure();

    fflush(stdout);
    exit(2);
}

void make_bytes(uint64_t seed, uint64_t stream, uint8_t* out, size_t len) {
    rng_t r;
    size_t i = 0;

    rng_init(&r, seed, stream);

    while (i < len) {
        uint64_t v = rng_next(&r);
        size_t n = len - i < 8 ? len - i : 8;

        memcpy(out + i, &v, n); // little endian

        i += n;
    }
}

uint64_t make_number(uint64_t seed, uint64_t stream) {
    rng_t r;

    rng_init(&r, seed, stream);

    return rng_next(&r);
}

void write_all(HANDLE h, const uint8_t* buf, size_t len, const char* what) {
    while (len > 0) {
        DWORD n = len > (1 << 20) ? (1 << 20) : (DWORD)len, done;

        if (!WriteFile(h, buf, n, &done, NULL) || done != n)
            die(what);

        buf += n;
        len -= n;
    }
}

void write_at(HANDLE h, uint64_t off, const uint8_t* buf, size_t len, const char* what) {
    LARGE_INTEGER li;
    li.QuadPart = (LONGLONG)off;

    if (!SetFilePointerEx(h, li, NULL, FILE_BEGIN))
        die(what);

    last_offset = off;
    last_length = len;

    write_all(h, buf, len, what);
}

size_t read_at(HANDLE h, uint64_t off, uint8_t* buf, size_t len, const char* what) {
    LARGE_INTEGER li;
    size_t total = 0;

    li.QuadPart = (LONGLONG)off;

    if (!SetFilePointerEx(h, li, NULL, FILE_BEGIN))
        die(what);

    while (total < len) {
        DWORD n = len - total > (1 << 20) ? (1 << 20) : (DWORD)(len - total), done;

        if (!ReadFile(h, buf + total, n, &done, NULL)) {
            if (GetLastError() == ERROR_HANDLE_EOF)
                break;

            die(what);
        }

        total += done;

        if (done < n) /* end of file */
            break;
    }

    return total;
}

void set_size(HANDLE h, uint64_t size, const char* what) {
    FILE_END_OF_FILE_INFO eof;
    eof.EndOfFile.QuadPart = (LONGLONG)size;

    if (!SetFileInformationByHandle(h, FileEndOfFileInfo, &eof, sizeof(eof)))
        die(what);
}

uint64_t get_size(HANDLE h) {
    LARGE_INTEGER li;

    if (!GetFileSizeEx(h, &li))
        die("GetFileSizeEx");

    return (uint64_t)li.QuadPart;
}

void enable_privilege(const wchar_t* name) {
    TOKEN_PRIVILEGES privileges = { .PrivilegeCount = 1, .Privileges[0].Attributes = SE_PRIVILEGE_ENABLED };
    HANDLE token;

    if (!OpenProcessToken(GetCurrentProcess(), TOKEN_ADJUST_PRIVILEGES, &token))
        die("OpenProcessToken");

    if (!LookupPrivilegeValueW(NULL, name, &privileges.Privileges[0].Luid) ||
        !AdjustTokenPrivileges(token, FALSE, &privileges, sizeof(privileges), NULL, NULL) ||
        GetLastError() != ERROR_SUCCESS)
        die("enabling a privilege");

    CloseHandle(token);
}
