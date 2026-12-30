// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Everyday work, for counting how much the filesystem writes to the disk for it.

#include "costs.h"

#define BLOCK 4096u

static const char* folder;

static const char* name(const char* prefix, int i) {
    static char paths[2][MAX_PATH];
    static int next;
    char* path = paths[next ^= 1]; // renaming needs two at a time

    snprintf(path, MAX_PATH, "%s\\%s%d", folder, prefix, i);

    return path;
}

static void write_sequentially(int mib) {
    HANDLE h = open_file(name("large", 0), GENERIC_WRITE, CREATE_ALWAYS, 0);

    for (int i = 0; i < mib; i++)
        write_all(h, data, MIB);

    CloseHandle(h);
}

// Changes random blocks of the large file, and lets the system decide when to write them.
static void write_scattered(int count, uint32_t blocks) {
    HANDLE h = open_file(name("large", 0), GENERIC_WRITE, OPEN_EXISTING, 0);

    for (int i = 0; i < count; i++)
        write_at(h, (uint64_t)(next_random() % blocks) * BLOCK, data + next_random() % BLOCK, BLOCK);

    CloseHandle(h);
}

// Like a program that writes a line to its log every now and then, and never forces anything.
static void write_lines(int seconds) {
    HANDLE h = open_file(name("log", 0), GENERIC_WRITE, CREATE_ALWAYS, 0);

    for (int i = 0; i < seconds * 10; i++) {
        write_all(h, data, 100);
        Sleep(100);
    }

    CloseHandle(h);
}

// Transactions as SQLite does them: the old pages go to a journal first, which is deleted at the end.
static void run_transactions(int count) {
    HANDLE db = open_file(name("large", 0), GENERIC_WRITE, OPEN_EXISTING, 0);

    for (int i = 0; i < count; i++) {
        HANDLE journal = open_file(name("journal", 0), GENERIC_WRITE, CREATE_ALWAYS, 0);

        write_all(journal, data, 512);
        write_all(journal, data, 3 * BLOCK);
        flush_file(journal);
        write_at(journal, 0, data + 1, 512);
        flush_file(journal);

        for (int page = 0; page < 3; page++)
            write_at(db, (uint64_t)(next_random() % 1024) * BLOCK, data + next_random() % BLOCK, BLOCK);

        flush_file(db);
        CloseHandle(journal);
        delete_file(name("journal", 0));
    }

    CloseHandle(db);
}

void run_wear(const char* dir, int count, const char* kind) {
    folder = dir;
    CreateDirectoryA(dir, NULL);

    if (!strcmp(kind, "idle"))
        Sleep((DWORD)count * 1000);
    else if (!strcmp(kind, "sequential"))
        write_sequentially(count);
    else if (!strcmp(kind, "scattered"))
        write_scattered(count, 64 * MIB / BLOCK);
    else if (!strcmp(kind, "log_lines"))
        write_lines(count);
    else if (!strcmp(kind, "database"))
        run_transactions(count);
    else if (!strcmp(kind, "small_files")) {
        for (int i = 0; i < count; i++)
            create_file(name("small", i), BLOCK / 2 + next_random() % (4 * BLOCK), false);
    } else if (!strcmp(kind, "renames")) {
        for (int i = 0; i < count; i++) {
            if (!MoveFileExA(name("small", i), name("renamed", i), 0))
                fail("renaming");
        }
    } else if (!strcmp(kind, "deletes")) {
        for (int i = 0; i < count; i++)
            delete_file(name("renamed", i));
    } else {
        SetLastError(ERROR_INVALID_PARAMETER);
        fail(kind);
    }
}
