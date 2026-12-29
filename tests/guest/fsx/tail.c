// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Uses a mapped view to write beyond the end of a file, which stays in the memory of its last page.
// However the file gets extended after that, these bytes have to be zeroes.

#include "fsx.h"

typedef enum { GROW_SIZE, GROW_WRITE, GROW_UNBUFFERED, GROW_APPEND, GROW_COUNT } growth;
typedef enum { APPEND_NOTHING, APPEND_AT_END, APPEND_OVER_END, APPEND_COUNT } appending;

static const char* const growth_names[] = { "SetEndOfFile", "a write further on", "an unbuffered write further on",
                                            "a short append, then SetEndOfFile" };

static const wchar_t* path;
static uint8_t want[8192]; // expected contents of the file
static uint8_t* page;

static HANDLE open_shared(DWORD disposition, DWORD flags) {
    HANDLE h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, disposition,
                           flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("opening");

    return h;
}

static void write_filled(HANDLE h, uint32_t at, uint32_t size, char filling, const char* what) {
    memset(want + at, filling, size);
    memcpy(page, want + at, size);
    write_at(h, at, page, size, what);
}

// Writes beyond the end of the file, within its last page.
static void leave_garbage(HANDLE h, uint32_t size) {
    HANDLE mapping = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL);
    uint8_t* view = mapping ? MapViewOfFile(mapping, FILE_MAP_WRITE, 0, 0, 0) : NULL;

    if (!view)
        die("mapping");

    memset(view + size, 0xEE, 4096 - size);
    UnmapViewOfFile(view);
    CloseHandle(mapping);
}

// Extends the file and returns its new size.
static uint32_t grow(HANDLE h, uint32_t size, growth how) {
    HANDLE unbuffered;

    switch (how) {
        case GROW_WRITE:
            write_filled(h, 3000, 10, 'd', "writing further on");

            return 3010;
        case GROW_UNBUFFERED:
            unbuffered = open_shared(OPEN_EXISTING, FILE_FLAG_NO_BUFFERING);

            write_filled(unbuffered, 4096, 4096, 'e', "writing unbuffered");
            CloseHandle(unbuffered);

            return 8192;
        case GROW_APPEND:
            write_filled(h, size, 5, 'c', "appending again");

            break;
        default:
            break;
    }

    set_size(h, 5000, "SetEndOfFile");

    return 5000;
}

// If closed is set, the handles are closed before extending the file.
static bool check_variant(growth how, appending append, bool closed) {
    HANDLE h = open_shared(CREATE_ALWAYS, 0);
    uint32_t size = 100;
    bool right = true;

    memset(want, 0, sizeof(want));
    write_filled(h, 0, size, 'a', "writing");
    leave_garbage(h, size);

    if (closed) {
        CloseHandle(h);

        h = open_shared(OPEN_EXISTING, 0);
    }

    if (append) {
        uint32_t at = append == APPEND_AT_END ? size : size - 30;

        write_filled(h, at, 80, 'b', "appending");

        size = at + 80;
    }

    size = grow(h, size, how);

    if (read_at(h, 0, page, size, "reading") != size)
        die("reading it all");

    for (uint32_t i = 0; i < size && right; i++) {
        if (page[i] == want[i])
            continue;

        printf("FAIL %s, %s%s: byte %u is %02x, not %02x\n", growth_names[how],
               append ? "after an append" : "with no append", closed ? ", reopened" : "", i, page[i], want[i]);

        right = false;
    }

    CloseHandle(h);

    return right;
}

int run_tail(int argc, wchar_t** argv) {
    int bad = 0;

    path = argv[0];
    page = VirtualAlloc(NULL, sizeof(want), MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    if (!page)
        die("alloc");

    for (int closed = 0; closed < 2; closed++)
        for (int append = 0; append < APPEND_COUNT; append++)
            for (int how = 0; how < GROW_COUNT; how++)
                bad += !check_variant((growth)how, (appending)append, closed);

    if (bad)
        return 1;

    printf("TAIL_OK\n");

    return 0;
}
