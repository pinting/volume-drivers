// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for directory listings that don't fit into the buffer of the caller.

#include "habits.h"

NTSTATUS NTAPI NtQueryDirectoryFile(HANDLE, HANDLE, PVOID, PVOID, PIO_STATUS_BLOCK, PVOID, ULONG, ULONG, BOOLEAN, PUNICODE_STRING,
                                    BOOLEAN);

#define OVERFLOW ((NTSTATUS)0x80000005)
#define NO_MORE_FILES ((NTSTATUS)0x80000006)
#define LONG_NAME L"a name that is so long that it doesn't fit into a small buffer"

// where FileNameLength and FileName are in the structures of each information class
static const struct {
    ULONG type, length_at, name_at, aligned;
} types[] = { { 1, 60, 64, 8 }, { 2, 60, 68, 8 }, { 3, 60, 94, 8 }, { 12, 8, 12, 4 }, { 37, 60, 104, 8 }, { 38, 60, 80, 8 },
              { 60, 60, 88, 8 } };

static const wchar_t* const names[] = { L"1", L"22", L"333", L"4444", L"55555", L"666666", L"7777777", L"88888888", LONG_NAME };

static int find_name(const wchar_t* name, ULONG bytes) {
    for (size_t i = 0; i < ARRAYSIZE(names); i++) {
        if (wcslen(names[i]) * sizeof(WCHAR) == bytes && !memcmp(names[i], name, bytes))
            return (int)i;
    }

    return -1;
}

// Lists the folder with a buffer of this size, and counts how often it gets each name.
static void list_with(HANDLE h, size_t t, ULONG size, unsigned* seen) {
    uint8_t* buf = malloc(size + 16);
    BOOLEAN restart = TRUE;
    IO_STATUS_BLOCK io;
    NTSTATUS st;

    while (memset(buf, 0xee, size + 16),
           !(st = NtQueryDirectoryFile(h, NULL, NULL, NULL, &io, buf, size, types[t].type, FALSE, NULL, restart))) {
        ULONG at = 0, next;

        restart = FALSE;

        do {
            ULONG bytes = *(ULONG*)(buf + at + types[t].length_at);
            int n = find_name((wchar_t*)(buf + at + types[t].name_at), bytes);

            if (at + types[t].name_at + bytes > io.Information || at % types[t].aligned)
                report("class %lu with %lu bytes: a name of %lu bytes at %lu, %Iu used", types[t].type, size, bytes, at,
                       io.Information);

            if (n >= 0)
                seen[n]++;

            next = *(ULONG*)(buf + at);
            at += next;
        } while (next);

        for (ULONG i = size; i < size + 16; i++) {
            if (buf[i] != 0xee)
                report("class %lu with %lu bytes: wrote past the end", types[t].type, size);
        }
    }

    if (st != NO_MORE_FILES)
        report("class %lu with %lu bytes ended with %08lx", types[t].type, size, st);

    free(buf);
}

// Asks for names with room for 4 characters. The first one that is longer gets cut, and the next call has to
// return it again, as programs use a larger buffer then.
static void cut_name(HANDLE h, size_t t) {
    ULONG room = types[t].name_at + 4 * sizeof(WCHAR), bytes, again;
    BOOLEAN restart = TRUE;
    uint8_t buf[1024];
    wchar_t cut[5] = { 0 };
    IO_STATUS_BLOCK io;
    NTSTATUS st;

    do {
        memset(buf, 0xee, sizeof(buf));
        st = NtQueryDirectoryFile(h, NULL, NULL, NULL, &io, buf, room, types[t].type, TRUE, NULL, restart);
        restart = FALSE;
    } while (!st);

    bytes = *(ULONG*)(buf + types[t].length_at);
    memcpy(cut, buf + types[t].name_at, 4 * sizeof(WCHAR));

    if (st != OVERFLOW || io.Information != room || bytes <= 4 * sizeof(WCHAR) || bytes > MAX_PATH)
        report("class %lu, a cut name: %08lx, %Iu bytes, a name of %lu bytes, %ls", types[t].type, st, io.Information, bytes, cut);

    memset(buf, 0, sizeof(buf));
    st = NtQueryDirectoryFile(h, NULL, NULL, NULL, &io, buf, sizeof(buf) - 2, types[t].type, TRUE, NULL, FALSE);
    again = *(ULONG*)(buf + types[t].length_at);

    if (st || again != bytes || memcmp(buf + types[t].name_at, cut, 4 * sizeof(WCHAR)))
        report("class %lu, after a cut name (%ls, %lu bytes): %08lx, %ls", types[t].type, cut, bytes, st,
               (wchar_t*)(buf + types[t].name_at));
}

void check_listing_in_small_buffers(void) {
    wchar_t name[MAX_PATH];
    HANDLE h;

    CreateDirectoryW(get_path(L"listing"), NULL);

    for (size_t i = 0; i < ARRAYSIZE(names); i++) {
        swprintf(name, MAX_PATH, L"listing\\%ls", names[i]);
        make_file(name, "x");
    }

    h = open_file(L"listing", FILE_LIST_DIRECTORY | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);

    for (size_t t = 0; t < ARRAYSIZE(types); t++) {
        for (ULONG size = 400; size < 408; size++) {
            unsigned seen[ARRAYSIZE(names)] = { 0 };

            list_with(h, t, size, seen);

            for (size_t i = 0; i < ARRAYSIZE(names); i++) {
                if (seen[i] != 1)
                    report("class %lu with %lu bytes: got %ls %u times", types[t].type, size, names[i], seen[i]);
            }
        }

        cut_name(h, t);
    }

    CloseHandle(h);
}
