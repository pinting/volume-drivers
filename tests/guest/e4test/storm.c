// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Changes metadata until the power is cut (test E8). We only log what has been flushed, and all of
// that has to be there afterwards.

#include "e4test.h"

static const wchar_t* dir;
static HANDLE acknowledged;

// Returns the path of a name with a number in the directory.
static const wchar_t* number(wchar_t* path, const wchar_t* prefix, int k) {
    swprintf(path, PATH_SIZE, L"%ls\\%ls_%d", dir, prefix, k);

    return path;
}

static void flush(HANDLE h) {
    if (!FlushFileBuffers(h))
        die("storm flush");
}

static void acknowledge(const char* format, ...) {
    char line[256];
    va_list args;
    DWORD done;
    int length;

    va_start(args, format);

    length = vsnprintf(line, sizeof(line), format, args);

    va_end(args);

    if (!WriteFile(acknowledged, line, (DWORD)length, &done, NULL))
        die("storm log");

    flush(acknowledged);
}

static HANDLE create_file(const wchar_t* path, const char* text) {
    HANDLE h = open_file(path, GENERIC_READ | GENERIC_WRITE | FILE_WRITE_EA, 0, CREATE_ALWAYS, 0);

    write_at(h, 0, text, (DWORD)strlen(text), "storm write");

    return h;
}

static void flush_and_close(HANDLE h) {
    flush(h);
    CloseHandle(h);
}

// Flushes the directory, which is what makes a new name permanent.
static void flush_folder(void) {
    flush_and_close(open_file(dir, GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, OPEN_EXISTING,
                              FILE_FLAG_BACKUP_SEMANTICS));
}

static void add_file(int k) {
    wchar_t path[PATH_SIZE];
    char body[64];

    snprintf(body, sizeof(body), "body-%d", k);
    flush_and_close(create_file(number(path, L"f", k), body));
    acknowledge("CREATE f_%d %s\n", k, body);
}

static void add_folder(int k) {
    wchar_t path[PATH_SIZE], file[PATH_SIZE];

    if (!CreateDirectoryW(number(path, L"d", k), NULL))
        die("storm mkdir");

    flush_and_close(create_file(join(file, path, L"in"), "in"));
    acknowledge("CREATE d_%d/in in\n", k);
}

static void add_hard_link(int k) {
    wchar_t path[PATH_SIZE], other[PATH_SIZE];

    CloseHandle(create_file(number(path, L"hl_a", k), "hl"));

    if (!CreateHardLinkW(number(other, L"hl_b", k), path, NULL))
        die("storm hardlink");

    flush_folder();
    acknowledge("CREATE hl_a_%d hl\nCREATE hl_b_%d hl\n", k, k);
}

static void add_renamed(int k) {
    wchar_t path[PATH_SIZE], renamed[PATH_SIZE];

    flush_and_close(create_file(number(path, L"tmp", k), "rn"));

    if (!MoveFileExW(path, number(renamed, L"ren", k), MOVEFILE_REPLACE_EXISTING))
        die("storm rename");

    flush_folder();
    acknowledge("CREATE ren_%d rn\n", k);
}

static void add_with_xattr(int k) {
    wchar_t path[PATH_SIZE];
    HANDLE h = create_file(number(path, L"ea", k), "ea");

    set_ea(h, "tag", "val", 3);
    flush_and_close(h);
    acknowledge("CREATE ea_%d ea\n", k);
}

int run_storm(int argc, wchar_t** argv) {
    static void (*const operations[])(int k) = { add_file, add_folder, add_hard_link, add_renamed, add_with_xattr };
    uint64_t random = _wcstoui64(argv[2], NULL, 10) * 0x9E3779B97F4A7C15ULL + 1;
    ULONGLONG end = GetTickCount64() + (ULONGLONG)_wtoi(argv[3]) * 1000;
    int k = 0;

    dir = argv[0];

    CreateDirectoryW(dir, NULL);

    acknowledged = open_file(argv[1], GENERIC_WRITE, FILE_SHARE_READ, CREATE_ALWAYS, FILE_FLAG_WRITE_THROUGH);

    for (; GetTickCount64() < end; k++) {
        uint64_t what = draw(&random) % ARRAYSIZE(operations);

        operations[k < 10 ? 0 : what](k);
    }

    CloseHandle(acknowledged);
    printf("STORM_OK ops=%d\n", k);

    return 0;
}
