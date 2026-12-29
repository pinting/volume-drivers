// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "e4test.h"

static wchar_t base[512];
static wchar_t pad[161]; // appended to the names to make them long, or empty

static int count_entries(const wchar_t* dir) {
    wchar_t pat[1024];

    swprintf(pat, 1024, L"\\\\?\\%ls\\*", dir);

    WIN32_FIND_DATAW fd;
    HANDLE f = FindFirstFileExW(pat, FindExInfoBasic, &fd, FindExSearchNameMatch, NULL, FIND_FIRST_EX_LARGE_FETCH);

    if (f == INVALID_HANDLE_VALUE)
        die("FindFirstFileExW");

    int n = 0;

    do {
        if (!wcscmp(fd.cFileName, L".") || !wcscmp(fd.cFileName, L".."))
            continue;

        n++;
    } while (FindNextFileW(f, &fd));

    if (GetLastError() != ERROR_NO_MORE_FILES)
        die("FindNextFileW");

    FindClose(f);

    return n;
}

// Returns the path of file i, either the original one or the one after renaming.
static const wchar_t* make_name(int i, bool renamed) {
    static wchar_t names[2][PATH_SIZE];
    wchar_t* path = names[renamed];

    if (pad[0])
        swprintf(path, PATH_SIZE, L"%ls\\%ls%ls_%08d", base, renamed ? L"r_" : L"", pad, i);
    else
        swprintf(path, PATH_SIZE, L"%ls\\%ls_%06d", base, renamed ? L"r" : L"f", i);

    return path;
}

static void expect_entries(const wchar_t* dir, int want, const char* when) {
    int got = count_entries(dir);

    if (got != want)
        fail("enum after %s: got %d want %d", when, got, want);
}

static void create_files(int count) {
    for (int i = 0; i < count; i++) {
        HANDLE h = CreateFileW(make_name(i, false), GENERIC_WRITE, 0, NULL, CREATE_NEW, FILE_ATTRIBUTE_NORMAL, NULL);

        if (h == INVALID_HANDLE_VALUE)
            fail("create #%d: win32=%lu", i, GetLastError());

        CloseHandle(h);
    }
}

// Deletes every other file, and renames every third of the remaining ones.
static void churn(int count, int* deleted, int* renamed) {
    for (int i = 0; i < count; i++) {
        if (i % 2 == 0) {
            if (!DeleteFileW(make_name(i, false)))
                fail("delete #%d: win32=%lu", i, GetLastError());

            (*deleted)++;
        } else if (i % 3 == 0) {
            if (!MoveFileW(make_name(i, false), make_name(i, true)))
                fail("rename #%d: win32=%lu", i, GetLastError());

            (*renamed)++;
        }
    }
}

// Looks up some of the files that were kept, i.e. the odd ones.
static void look_up(int count) {
    int step = count > 200 ? (count / 100 + 1) & ~1 : 2;

    for (int i = 1; i < count; i += step) {
        const wchar_t* path = make_name(i, i % 3 == 0);

        if (GetFileAttributesW(path) == INVALID_FILE_ATTRIBUTES)
            fail("lookup #%d (%ls): win32=%lu", i, path, GetLastError());
    }
}

static void expect_not_empty(const wchar_t* dir) {
    if (RemoveDirectoryW(dir))
        fail("non-empty directory %ls was removed", dir);

    if (GetLastError() != ERROR_DIR_NOT_EMPTY)
        fail("non-empty rmdir error %lu (want %lu)", GetLastError(), (unsigned long)ERROR_DIR_NOT_EMPTY);
}

// Checks that a directory can only be removed when it's empty.
static void check_removal(void) {
    wchar_t sub[PATH_SIZE], file[PATH_SIZE];

    join(sub, base, L"empty_sub");
    join(file, sub, L"one");

    if (!CreateDirectoryW(sub, NULL))
        die("CreateDirectory empty_sub");

    write_text(file, "1", 0);
    expect_not_empty(sub);

    if (!DeleteFileW(file))
        die("DeleteFile one");

    if (!RemoveDirectoryW(sub))
        die("RemoveDirectory empty_sub");
}

int run_dirs(int argc, wchar_t** argv) {
    int count = _wtoi(argv[1]), deleted = 0, renamed = 0;
    bool long_names = argc >= 3 && !wcscmp(argv[2], L"long");

    swprintf(base, 512, L"\\\\?\\%ls", argv[0]);
    CreateDirectoryW(base, NULL);

    for (int i = 0; long_names && i < 160; i++)
        pad[i] = L'a' + (i % 26);

    create_files(count);
    expect_entries(argv[0], count, "create");
    expect_not_empty(base);
    churn(count, &deleted, &renamed);
    expect_entries(argv[0], count - deleted, "churn");
    look_up(count);
    check_removal();

    printf("DIRS_OK created=%d deleted=%d renamed=%d remaining=%d\n", count, deleted, renamed, count - deleted);

    return 0;
}
