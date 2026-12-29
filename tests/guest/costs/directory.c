// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// A single directory with very many files.

#include "costs.h"

#define CHANGES 2000
#define LOOKUPS 5000

static int list(const char* dir, DWORD flags) {
    char pattern[MAX_PATH];
    WIN32_FIND_DATAA found;
    int count = 0;
    HANDLE h;

    snprintf(pattern, MAX_PATH, "%s\\*", dir);
    h = FindFirstFileExA(pattern, FindExInfoBasic, &found, FindExSearchNameMatch, NULL, flags);

    if (h == INVALID_HANDLE_VALUE)
        fail("listing");

    do {
        if (found.cFileName[0] != '.')
            count++;
    } while (FindNextFileA(h, &found));

    if (GetLastError() != ERROR_NO_MORE_FILES)
        fail("listing");

    FindClose(h);

    return count;
}

static void check_list(const char* dir, DWORD flags, int count, const char* name) {
    double start = get_ms();

    if (list(dir, flags) != count)
        fail("wrong number of files");

    if (name)
        printf("RESULT %s ms=%.1f\n", name, get_ms() - start);
}

static void look_up(const char* path) {
    if (GetFileAttributesA(path) == INVALID_FILE_ATTRIBUTES)
        fail("querying");
}

void make_directory(const char* dir, int count) {
    char path[MAX_PATH];
    double start = get_ms();
    int part = count / 4;

    if (!CreateDirectoryA(dir, NULL))
        fail("creating the directory");

    for (int i = 0; i < count; i++) {
        snprintf(path, MAX_PATH, "%s\\file%07d.txt", dir, i);
        create_file(path, 0, false);

        if (i % part == part - 1) {
            printf("RESULT create_until_%d us=%.1f\n", i + 1, (get_ms() - start) * 1000 / part);
            start = get_ms();
        }
    }
}

void use_directory(const char* dir, int count) {
    char path[MAX_PATH], other[MAX_PATH];
    double start = get_ms();

    snprintf(path, MAX_PATH, "%s\\file%07d.txt", dir, count / 2);
    look_up(path);
    printf("RESULT first_look ms=%.1f\n", get_ms() - start);

    for (int i = 0; i < 2; i++) {
        check_list(dir, 0, count, "list");
        check_list(dir, FIND_FIRST_EX_LARGE_FETCH, count, "list_large");
    }

    start = get_ms();

    // different case than the names on the disk
    for (int i = 0; i < LOOKUPS; i++) {
        snprintf(path, MAX_PATH, "%s\\FILE%07d.TXT", dir, (int)(next_random() % (uint32_t)count));
        look_up(path);
    }

    printf("RESULT stat us=%.1f\n", (get_ms() - start) * 1000 / LOOKUPS);
    start = get_ms();

    for (int i = 0; i < CHANGES; i++) {
        snprintf(path, MAX_PATH, "%s\\new%05d.txt", dir, i);
        create_file(path, 0, false);
    }

    printf("RESULT create_more us=%.1f\n", (get_ms() - start) * 1000 / CHANGES);
    start = get_ms();

    for (int i = 0; i < CHANGES; i++) {
        snprintf(path, MAX_PATH, "%s\\new%05d.txt", dir, i);
        snprintf(other, MAX_PATH, "%s\\other%05d.txt", dir, i);

        if (!MoveFileA(path, other))
            fail("renaming");
    }

    printf("RESULT rename us=%.1f\n", (get_ms() - start) * 1000 / CHANGES);
    start = get_ms();

    for (int i = 0; i < CHANGES; i++) {
        snprintf(other, MAX_PATH, "%s\\other%05d.txt", dir, i);
        delete_file(other);
    }

    printf("RESULT delete us=%.1f\n", (get_ms() - start) * 1000 / CHANGES);
    check_list(dir, 0, count, NULL);
}
