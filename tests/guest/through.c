/* SPDX-License-Identifier: LGPL-2.1-or-later
 * Copyright (C) 2026 Dénes Tornyi */

/* Changes that are to be on the disk when the call returns, for test F33: FlushFileBuffers,
 * FILE_FLAG_WRITE_THROUGH, MOVEFILE_WRITE_THROUGH. The test copies the disk after each, without
 * what was only in its cache, and looks at the copies later.
 *
 *   through prepare <directory>     the files as they are before, flushed with their volume
 *   through <change> <directory>    makes one change, and prints THROUGH_OK
 *   through check <directory>       for each change: "<change>: done", "not done" or "damaged ..."
 *   through list                    the changes, in the order in which they are to be made
 */

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>

#define OLD_LEN 200000u
#define BIG (1u << 20)
#define SOME_TIME 131000000000000000LL   /* in 2016 */

static const wchar_t* dir;
static uint8_t* page;   /* BIG bytes, aligned for unbuffered writes */

static const wchar_t* in_dir(const wchar_t* name) {
    static wchar_t buf[4][MAX_PATH];
    static int n;
    wchar_t* p = buf[n++ % 4];

    _snwprintf(p, MAX_PATH, L"%ls\\%ls", dir, name);

    p[MAX_PATH - 1] = 0;

    return p;
}

static void fail(const char* what) {
    printf("FAIL %s: error %lu\n", what, GetLastError());
    exit(1);
}

/* what the file called name holds in its version ver (0: before the change) at off */
static uint8_t at(const wchar_t* name, int ver, uint32_t off) {
    return (uint8_t)((off * 2654435761u >> 13) + name[0] * 31 + name[1] * 7 + ver * 101);
}

static HANDLE open_file(const wchar_t* name, DWORD access, DWORD disposition, DWORD flags) {
    HANDLE h = CreateFileW(in_dir(name), access, FILE_SHARE_READ, NULL, disposition, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        fail("opening a file");

    return h;
}

static void put(HANDLE h, const wchar_t* name, int ver, uint32_t off, uint32_t len) {
    LARGE_INTEGER pos = { .QuadPart = off };
    DWORD n;

    for (uint32_t i = 0; i < len; i++)
        page[i] = at(name, ver, off + i);

    if (!SetFilePointerEx(h, pos, NULL, FILE_BEGIN) || !WriteFile(h, page, len, &n, NULL) || n != len)
        fail("writing");
}

static void new_file(const wchar_t* name, uint32_t len, DWORD flags, bool flush) {
    HANDLE h = open_file(name, GENERIC_WRITE, CREATE_NEW, flags);

    if (len)
        put(h, name, 1, 0, len);

    if (flush && !FlushFileBuffers(h))
        fail("FlushFileBuffers");

    CloseHandle(h);
}

/* ---- the changes ---- */

static void do_flush(void) {
    new_file(L"flush", 300000, 0, true);
}

static void do_create(void) {
    new_file(L"create", 300000, FILE_FLAG_WRITE_THROUGH, false);
}

static void do_direct(void) {
    new_file(L"direct", 262144, FILE_FLAG_WRITE_THROUGH | FILE_FLAG_NO_BUFFERING, false);
}

static void do_empty(void) {
    new_file(L"empty", 0, FILE_FLAG_WRITE_THROUGH, false);
}

static void do_overwrite(void) {
    HANDLE h = open_file(L"overwrite", GENERIC_WRITE, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH);

    put(h, L"overwrite", 1, 4000, 100000);
    CloseHandle(h);
}

static void do_append(void) {
    HANDLE h = open_file(L"append", GENERIC_WRITE, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH);

    put(h, L"append", 0, OLD_LEN, 777);
    CloseHandle(h);
}

static void do_truncate(void) {
    HANDLE h = open_file(L"truncate", GENERIC_WRITE, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH);

    if (SetFilePointer(h, 5000, NULL, FILE_BEGIN) != 5000 || !SetEndOfFile(h))
        fail("SetEndOfFile");

    CloseHandle(h);
}

static void do_rename(void) {
    if (!MoveFileExW(in_dir(L"rename"), in_dir(L"renamed"), MOVEFILE_WRITE_THROUGH))
        fail("MoveFileEx");
}

static void do_replace(void) {
    if (!MoveFileExW(in_dir(L"tmp"), in_dir(L"replace"), MOVEFILE_WRITE_THROUGH | MOVEFILE_REPLACE_EXISTING))
        fail("MoveFileEx");
}

static void do_delete(void) {
    HANDLE h = open_file(L"delete", DELETE, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH);
    FILE_DISPOSITION_INFO info = { TRUE };

    if (!SetFileInformationByHandle(h, FileDispositionInfo, &info, sizeof(info)))
        fail("deleting");

    CloseHandle(h);
}

static void do_time(void) {
    HANDLE h = open_file(L"time", FILE_WRITE_ATTRIBUTES, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH);
    FILE_BASIC_INFO info = { .LastWriteTime.QuadPart = SOME_TIME };

    if (!SetFileInformationByHandle(h, FileBasicInfo, &info, sizeof(info)))
        fail("setting the time");

    CloseHandle(h);
}

/* ---- what is there ---- */

enum { NOT_DONE, DONE, DAMAGED };

static bool there(const wchar_t* name) {
    return GetFileAttributesW(in_dir(name)) != INVALID_FILE_ATTRIBUTES;
}

/* the file has len bytes of version ver, but for those from lo to hi, which are of version 1 */
static bool holds(const wchar_t* path, const wchar_t* name, int ver, uint32_t len, uint32_t lo, uint32_t hi) {
    HANDLE h = CreateFileW(in_dir(path), GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
    DWORD n = 0;
    bool ok = h != INVALID_HANDLE_VALUE && ReadFile(h, page, BIG, &n, NULL) && n == len;

    for (uint32_t i = 0; ok && i < len; i++)
        ok = page[i] == at(name, i >= lo && i < hi ? 1 : ver, i);

    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);

    return ok;
}

static int created(const wchar_t* name, uint32_t len) {
    return !there(name) ? NOT_DONE : holds(name, name, 1, len, 0, 0) ? DONE : DAMAGED;
}

static int changed(const wchar_t* name, bool now) {
    return now ? DONE : holds(name, name, 0, OLD_LEN, 0, 0) ? NOT_DONE : DAMAGED;
}

static int is_flush(void) {
    return created(L"flush", 300000);
}

static int is_create(void) {
    return created(L"create", 300000);
}

static int is_direct(void) {
    return created(L"direct", 262144);
}

static int is_empty(void) {
    return created(L"empty", 0);
}

static int is_overwrite(void) {
    return changed(L"overwrite", holds(L"overwrite", L"overwrite", 0, OLD_LEN, 4000, 104000));
}

static int is_append(void) {
    return changed(L"append", holds(L"append", L"append", 0, OLD_LEN + 777, 0, 0));
}

static int is_truncate(void) {
    return changed(L"truncate", holds(L"truncate", L"truncate", 0, 5000, 0, 0));
}

static int is_rename(void) {
    return there(L"renamed") ? !there(L"rename") && holds(L"renamed", L"rename", 0, OLD_LEN, 0, 0) ? DONE : DAMAGED
                             : changed(L"rename", false);
}

static int is_replace(void) {
    return !there(L"tmp") ? holds(L"replace", L"tmp", 0, OLD_LEN, 0, 0) ? DONE : DAMAGED
                          : changed(L"tmp", false) == NOT_DONE ? changed(L"replace", false) : DAMAGED;
}

static int is_delete(void) {
    return changed(L"delete", !there(L"delete"));
}

static int is_time(void) {
    WIN32_FILE_ATTRIBUTE_DATA a = { 0 };

    GetFileAttributesExW(in_dir(L"time"), GetFileExInfoStandard, &a);

    return changed(L"time",
                   ((uint64_t)a.ftLastWriteTime.dwHighDateTime << 32 | a.ftLastWriteTime.dwLowDateTime) == SOME_TIME &&
                   holds(L"time", L"time", 0, OLD_LEN, 0, 0));
}

static const struct {
    const wchar_t* name;
    void (*make)(void);
    int (*look)(void);
} changes[] = {
    { L"flush", do_flush, is_flush },             { L"create", do_create, is_create },
    { L"direct", do_direct, is_direct },          { L"overwrite", do_overwrite, is_overwrite },
    { L"append", do_append, is_append },          { L"truncate", do_truncate, is_truncate },
    { L"rename", do_rename, is_rename },          { L"replace", do_replace, is_replace },
    { L"delete", do_delete, is_delete },          { L"time", do_time, is_time },
    { L"empty", do_empty, is_empty },
};
#define CHANGES (sizeof(changes) / sizeof(changes[0]))

static int prepare(void) {
    static const wchar_t* const names[] = { L"overwrite", L"append", L"truncate", L"rename", L"tmp", L"replace",
                                            L"delete", L"time" };

    wchar_t volume[] = L"\\\\.\\X:";
    HANDLE h;

    for (size_t i = 0; i < sizeof(names) / sizeof(names[0]); i++) {
        h = open_file(names[i], GENERIC_WRITE, CREATE_NEW, 0);

        put(h, names[i], 0, 0, OLD_LEN);

        if (!FlushFileBuffers(h))
            fail("FlushFileBuffers");

        CloseHandle(h);
    }

    volume[4] = dir[0];
    h = CreateFileW(volume, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0,
                    NULL);

    if (h == INVALID_HANDLE_VALUE || !FlushFileBuffers(h))
        fail("flushing the volume");

    CloseHandle(h);
    printf("THROUGH_OK\n");

    return 0;
}

int wmain(int argc, wchar_t** argv) {
    static const char* const found[] = { "not done", "done", "damaged" };

    setvbuf(stdout, NULL, _IONBF, 0);

    page = VirtualAlloc(NULL, BIG, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    if (argc == 2 && !wcscmp(argv[1], L"list")) {
        for (size_t i = 0; i < CHANGES; i++)
            printf("%ls\n", changes[i].name);

        return 0;
    }

    if (argc != 3 || !page) {
        printf("usage: see the comment at the top of through.c\n");

        return 2;
    }

    dir = argv[2];

    if (!wcscmp(argv[1], L"prepare"))
        return prepare();

    for (size_t i = 0; i < CHANGES; i++) {
        if (!wcscmp(argv[1], L"check"))
            printf("%ls: %s\n", changes[i].name, found[changes[i].look()]);
        else if (!wcscmp(argv[1], changes[i].name)) {
            changes[i].make();
            printf("THROUGH_OK\n");
        }
    }

    return 0;
}
