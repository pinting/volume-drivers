// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Writes that programs force to the disk, in the ways that databases, editors and logs do this.

#include "costs.h"

#define BLOCK 4096u
#define EXISTING (64u * MIB) // size of the file that's overwritten

static char existing[MAX_PATH], appended[MAX_PATH];
static const char* root;

static const char* name_new(int i) {
    static char path[MAX_PATH];

    snprintf(path, MAX_PATH, "%s\\new%d", root, i);

    return path;
}

// Writes size bytes to random places in the existing file.
static void overwrite(int count, DWORD size, DWORD flags, bool flush) {
    HANDLE h = open_file(existing, GENERIC_WRITE, OPEN_EXISTING, flags);
    char* buf = VirtualAlloc(NULL, MIB, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    memcpy(buf, data, MIB);

    for (int i = 0; i < count; i++) {
        buf[0] = (char)i;
        write_at(h, (uint64_t)(next_random() % (EXISTING / size)) * size, buf, size);

        if (flush)
            flush_file(h);
    }

    VirtualFree(buf, 0, MEM_RELEASE);
    CloseHandle(h);
}

static void append(int count) {
    HANDLE h = open_file(appended, GENERIC_WRITE, OPEN_ALWAYS, 0);
    LARGE_INTEGER zero = { 0 };

    if (!SetFilePointerEx(h, zero, NULL, FILE_END))
        fail("seeking");

    for (int i = 0; i < count; i++) {
        write_all(h, data, BLOCK);
        flush_file(h);
    }

    CloseHandle(h);
}

static void create_new(int count) {
    for (int i = 0; i < count; i++)
        create_file(name_new(i), BLOCK, true);
}

// Saves a file like an editor does: writes a new one, and puts it in the old one's place.
static void replace(int count) {
    char target[MAX_PATH];

    snprintf(target, MAX_PATH, "%s\\saved", root);

    for (int i = 0; i < count; i++) {
        create_file(name_new(0), BLOCK, true);

        if (!MoveFileExA(name_new(0), target, MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH))
            fail("replacing");
    }
}

void prepare_forced(const char* dir) {
    HANDLE h;

    CreateDirectoryA(dir, NULL);
    snprintf(existing, MAX_PATH, "%s\\existing", dir);
    h = open_file(existing, GENERIC_WRITE, CREATE_ALWAYS, 0);

    for (uint32_t i = 0; i < EXISTING / MIB; i++)
        write_all(h, data, sizeof(data));

    flush_file(h);
    CloseHandle(h);
}

void run_forced(const char* dir, int count, const char* kind) {
    double start;

    root = dir;
    snprintf(existing, MAX_PATH, "%s\\existing", dir);
    snprintf(appended, MAX_PATH, "%s\\appended", dir);
    start = get_ms();

    if (!strcmp(kind, "flush_4k"))
        overwrite(count, BLOCK, 0, true);
    else if (!strcmp(kind, "through_4k"))
        overwrite(count, BLOCK, FILE_FLAG_WRITE_THROUGH, false);
    else if (!strcmp(kind, "uncached_4k"))
        overwrite(count, BLOCK, FILE_FLAG_WRITE_THROUGH | FILE_FLAG_NO_BUFFERING, false);
    else if (!strcmp(kind, "flush_64k"))
        overwrite(count, 16 * BLOCK, 0, true);
    else if (!strcmp(kind, "flush_1m"))
        overwrite(count, MIB, 0, true);
    else if (!strcmp(kind, "append_4k"))
        append(count);
    else if (!strcmp(kind, "create_4k"))
        create_new(count);
    else if (!strcmp(kind, "replace_4k"))
        replace(count);
    else {
        SetLastError(ERROR_INVALID_PARAMETER);
        fail(kind);
    }

    printf("RESULT us=%.2f\n", (get_ms() - start) * 1000 / count);

    // not part of the measurement: the next round creates the same files again
    if (!strcmp(kind, "create_4k")) {
        for (int i = 0; i < count; i++)
            delete_file(name_new(i));
    }
}
