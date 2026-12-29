// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Makes changes through both paths to a directory, which have to be visible through both of them.

#include "lan.h"

#define FILES 5
#define LARGEST (300u << 10)

typedef struct {
    int number;
    bool exists;
    uint8_t* data; // expected contents
    uint32_t size;
    HANDLE kept[2]; // one for each side
    char last[160]; // last change, for reporting failures
} file;

typedef struct {
    uint32_t offset, length;
} span;

static file files[FILES];
static uint8_t* buf;
static uint64_t random_state;
static unsigned long steps, late;
static ULONGLONG latest;

static uint32_t below(uint32_t n) {
    random_state ^= random_state >> 12;
    random_state ^= random_state << 25;
    random_state ^= random_state >> 27;

    return (uint32_t)((random_state * 0x2545F4914F6CDD1DULL) >> 33) % n;
}

static __declspec(noreturn) void die(const file* f, const char* what, int side) {
    DWORD error = GetLastError();

    printf("FAIL step %lu, file %d, %s %s: error %lu; last change: %s\n", steps, f->number, what, sides[side], error,
           f->last);

    exit(1);
}

static void make_path(const file* f, int side, wchar_t* path) {
    swprintf(path, MAX_PATH, L"%ls\\lan%d.dat", dirs[side], f->number);
}

static HANDLE open_file(const file* f, int side, DWORD disposition) {
    wchar_t path[MAX_PATH];

    make_path(f, side, path);

    // the client caches for several seconds that a file didn't exist
    for (int i = 0;; i++) {
        HANDLE h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE | DELETE, SHARE_ALL, NULL, disposition, 0, NULL);

        if (h != INVALID_HANDLE_VALUE)
            return h;

        if (side == 0 || i == 150 || (GetLastError() != ERROR_FILE_NOT_FOUND && GetLastError() != ERROR_ACCESS_DENIED))
            die(f, "opening", side);

        Sleep(100);
    }
}

// Returns the handle for a step, which is either one that stays open or a new one.
static HANDLE take_handle(file* f, int side, bool* fresh) {
    *fresh = below(3) == 0;

    if (*fresh)
        return open_file(f, side, OPEN_EXISTING);

    if (!f->kept[side])
        f->kept[side] = open_file(f, side, OPEN_EXISTING);

    return f->kept[side];
}

static void close_kept(file* f) {
    for (int side = 0; side < 2; side++) {
        if (f->kept[side])
            CloseHandle(f->kept[side]);

        f->kept[side] = NULL;
    }
}

static void put_back(file* f, HANDLE h, bool fresh) {
    if (fresh)
        CloseHandle(h);
    else if (below(40) == 0)
        close_kept(f);
}

static uint32_t choose_length(void) {
    return 1 + below(below(4) ? 5000 : 70000);
}

// Compares part of the file with its expected contents.
static bool is_same(const file* f, HANDLE h, int side, span at, char* why) {
    OVERLAPPED o = { .Offset = at.offset };
    DWORD got = 0, want = at.offset >= f->size ? 0 : min(at.length, f->size - at.offset);
    LARGE_INTEGER size;

    if (!GetFileSizeEx(h, &size))
        die(f, "asking for the size", side);

    if (size.QuadPart != f->size) {
        sprintf(why, "the size is %lld, not %u", size.QuadPart, f->size);

        return false;
    }

    if (!ReadFile(h, buf, at.length, &got, &o) && GetLastError() != ERROR_HANDLE_EOF)
        die(f, "reading", side);

    if (got != want) {
        sprintf(why, "%lu bytes at %u, not %lu", got, at.offset, want);

        return false;
    }

    for (uint32_t i = 0; i < got; i++) {
        if (buf[i] == f->data[at.offset + i])
            continue;

        sprintf(why, "byte %u is %02x, not %02x", at.offset + i, buf[i], f->data[at.offset + i]);

        return false;
    }

    return true;
}

static void check_part(const file* f, HANDLE h, int side, span at) {
    ULONGLONG start = GetTickCount64(), waited = 0;
    char why[120];

    if (is_same(f, h, side, at, why))
        return;

    // only the client is allowed to notice changes late, and not by much
    while (side == 1 && waited < 3000) {
        Sleep(2);

        waited = GetTickCount64() - start;

        if (is_same(f, h, side, at, why)) {
            late++;
            latest = max(latest, waited);

            return;
        }
    }

    printf("FAIL step %lu, file %d, read %s: %s (size %u); last change: %s\n", steps, f->number, sides[side], why,
           f->size, f->last);

    exit(1);
}

static void create_file(file* f, int side) {
    CloseHandle(open_file(f, side, CREATE_NEW));

    f->exists = true;
    f->size = 0;

    sprintf(f->last, "created %s", sides[side]);
}

static void write_part(file* f, int side) {
    // often at the end of the file
    span at = { .offset = below(3) ? below(f->size + 1) : f->size, .length = choose_length() };
    OVERLAPPED o = { .Offset = at.offset };
    bool fresh;
    DWORD done;
    HANDLE h;

    if (at.offset + at.length > LARGEST)
        return;

    h = take_handle(f, side, &fresh);

    for (uint32_t i = 0; i < at.length; i++)
        buf[i] = (uint8_t)(steps * 31 + i * 7);

    if (!WriteFile(h, buf, at.length, &done, &o) || done != at.length)
        die(f, "writing", side);

    memcpy(f->data + at.offset, buf, at.length);

    f->size = max(f->size, at.offset + at.length);

    sprintf(f->last, "step %lu wrote %u+%u %s, %s handle", steps, at.offset, at.length, sides[side],
            fresh ? "a new" : "the open");

    if (below(8) == 0 && !FlushFileBuffers(h))
        die(f, "flushing", side);

    put_back(f, h, fresh);
}

static void change_size(file* f, int side) {
    uint32_t size = below(2) ? below(LARGEST) : below(f->size + 1);
    LARGE_INTEGER to = { .QuadPart = size };
    bool fresh;
    HANDLE h = take_handle(f, side, &fresh);

    if (!SetFilePointerEx(h, to, NULL, FILE_BEGIN) || !SetEndOfFile(h))
        die(f, "changing the size", side);

    if (size > f->size)
        memset(f->data + f->size, 0, size - f->size);

    f->size = size;

    sprintf(f->last, "step %lu set the size to %u %s, %s handle", steps, size, sides[side],
            fresh ? "a new" : "the open");

    put_back(f, h, fresh);
}

static void delete_file(file* f, int side) {
    wchar_t path[MAX_PATH];

    close_kept(f);
    make_path(f, side, path);

    if (!DeleteFileW(path))
        die(f, "deleting", side);

    f->exists = false;
}

// Saves the file by writing a new one and replacing the old one with it.
static void replace_file(file* f, int side) {
    uint32_t size = below(60000);
    wchar_t path[MAX_PATH], new_path[MAX_PATH];
    DWORD done;
    HANDLE h;

    close_kept(f);
    make_path(f, side, path);
    swprintf(new_path, MAX_PATH, L"%ls\\new%lu.tmp", dirs[side], steps);
    memset(f->data, (int)steps, size);

    h = CreateFileW(new_path, GENERIC_WRITE, 0, NULL, CREATE_NEW, 0, NULL);

    if (h == INVALID_HANDLE_VALUE || !WriteFile(h, f->data, size, &done, NULL) || done != size)
        die(f, "writing the new file", side);

    CloseHandle(h);

    if (!MoveFileExW(new_path, path, MOVEFILE_REPLACE_EXISTING))
        die(f, "replacing", side);

    f->size = size;

    sprintf(f->last, "step %lu replaced it %s", steps, sides[side]);
}

static void read_part(file* f, int side) {
    span at = { .offset = below(f->size + 1), .length = choose_length() };
    bool fresh;
    HANDLE h = take_handle(f, side, &fresh);

    check_part(f, h, side, at);
    put_back(f, h, fresh);
}

static void do_step(void) {
    file* f = &files[below(FILES)];
    int side = (int)below(2);
    uint32_t dice = below(100);

    if (!f->exists)
        create_file(f, side);
    else if (dice < 40)
        write_part(f, side);
    else if (dice < 48)
        change_size(f, side);
    else if (dice < 50)
        delete_file(f, side);
    else if (dice < 53)
        replace_file(f, side);
    else
        read_part(f, side);
}

static void check_all(void) {
    for (int i = 0; i < FILES; i++) {
        file* f = &files[i];

        for (int side = 0; f->exists && side < 2; side++) {
            HANDLE h = open_file(f, side, OPEN_EXISTING);

            check_part(f, h, side, (span){ 0, LARGEST });
            CloseHandle(h);
        }

        close_kept(f);
    }
}

int run_coherent(uint64_t seed, DWORD seconds) {
    ULONGLONG end = GetTickCount64() + seconds * 1000ull;

    buf = malloc(LARGEST);
    random_state = seed * 0x9E3779B97F4A7C15ULL + 1;

    for (int i = 0; i < FILES; i++) {
        wchar_t path[MAX_PATH];

        files[i].number = i;
        files[i].data = calloc(1, LARGEST);

        if (!buf || !files[i].data)
            die(&files[i], "allocating memory", 0);

        make_path(&files[i], 0, path);
        DeleteFileW(path); // from a previous round
    }

    for (; GetTickCount64() < end; steps++)
        do_step();

    check_all();
    printf("LAN_OK %lu steps; %lu reads through the share were late, by up to %llu ms\n", steps, late, latest);

    return 0;
}
