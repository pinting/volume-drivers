// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// A file in very many nested directories (test F47). Kernel stacks are small, so a filesystem that calls
// itself for each directory on the way crashes Windows.
//
//   deep make DIR DEPTH      creates the directories and the file, and prints its ID
//   deep id DIR DEPTH ID     opens the file by its ID, which works without knowing any directory
//   deep path DIR DEPTH      opens it by its path
//   deep change DIR DEPTH    writes something else to it
//   deep delete DIR DEPTH    deletes everything, beginning at the bottom

#define _CRT_SECURE_NO_WARNINGS
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <windows.h>

#define MAX_PATH_LENGTH 32000
#define NAME L"\\d"
#define FILE_NAME L"\\bottom"

static const char text[] = "at the bottom";
static wchar_t path[MAX_PATH_LENGTH + 100];

static void fail(const char* what) {
    printf("FAIL %s: error %lu\n", what, GetLastError());
    exit(1);
}

// Sets path to the directory at this depth. The one at 0 is dir itself.
static void go_to(const wchar_t* dir, int depth) {
    size_t len = (size_t)_snwprintf(path, MAX_PATH_LENGTH, L"\\\\?\\%ls", dir);

    if (len + (size_t)depth * wcslen(NAME) > MAX_PATH_LENGTH)
        fail("the path is too long");

    for (int i = 0; i < depth; i++) {
        wcscpy(path + len, NAME);
        len += wcslen(NAME);
    }
}

static HANDLE open_bottom(const wchar_t* dir, int depth, DWORD access, DWORD disposition) {
    HANDLE h;

    go_to(dir, depth);
    wcscat(path, FILE_NAME);

    h = CreateFileW(path, access, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, disposition, 0, NULL);
    if (h == INVALID_HANDLE_VALUE)
        fail("opening the file by its path");

    return h;
}

static void write_text(HANDLE h, const char* s) {
    DWORD n;

    if (!WriteFile(h, s, (DWORD)strlen(s), &n, NULL) || n != strlen(s))
        fail("writing");
}

static void make(const wchar_t* dir, int depth) {
    FILE_ID_INFO id;
    HANDLE h;

    for (int i = 0; i <= depth; i++) {
        go_to(dir, i);

        if (!CreateDirectoryW(path, NULL) && (i > 0 || GetLastError() != ERROR_ALREADY_EXISTS))
            fail("creating a directory");
    }

    h = open_bottom(dir, depth, GENERIC_READ | GENERIC_WRITE, CREATE_NEW);
    write_text(h, text);

    if (GetFileInformationByHandleEx(h, FileIdInfo, &id, sizeof(id))) {
        printf("ID ");

        for (int i = 0; i < 16; i++)
            printf("%02x", id.FileId.Identifier[i]);

        printf("\n");
    }

    CloseHandle(h);
}

// The file has to contain the text, and know the names of all directories above it.
static void check(HANDLE h, const wchar_t* dir, int depth) {
    static wchar_t final[MAX_PATH_LENGTH + 100];
    char buf[100] = "";
    DWORD n;

    if (!ReadFile(h, buf, sizeof(buf) - 1, &n, NULL) || strcmp(buf, text))
        fail("reading the file");

    go_to(dir, depth);
    wcscat(path, FILE_NAME);

    n = GetFinalPathNameByHandleW(h, final, MAX_PATH_LENGTH, 0);
    if (n == 0 || _wcsicmp(final, path)) {
        printf("its path is %lu characters long instead of %u\n", n, (unsigned)wcslen(path));
        fail("the path of the file");
    }

    CloseHandle(h);
}

static HANDLE open_by_id(const wchar_t* dir, const wchar_t* hex) {
    FILE_ID_DESCRIPTOR fid = { .dwSize = sizeof(fid), .Type = ExtendedFileIdType };
    HANDLE hint, h;

    for (int i = 0; i < 16; i++) {
        unsigned int byte;

        if (swscanf(hex + 2 * i, L"%2x", &byte) != 1)
            fail("the ID");

        fid.ExtendedFileId.Identifier[i] = (BYTE)byte;
    }

    hint = CreateFileW(dir, FILE_READ_ATTRIBUTES, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, NULL);
    if (hint == INVALID_HANDLE_VALUE)
        fail("opening the topmost directory");

    h = OpenFileById(hint, &fid, GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, 0);
    if (h == INVALID_HANDLE_VALUE)
        fail("opening the file by its ID");

    CloseHandle(hint);

    return h;
}

static void delete_all(const wchar_t* dir, int depth) {
    go_to(dir, depth);
    wcscat(path, FILE_NAME);

    if (!DeleteFileW(path))
        fail("deleting the file");

    for (int i = depth; i >= 0; i--) {
        go_to(dir, i);

        if (!RemoveDirectoryW(path))
            fail("deleting a directory");
    }
}

int wmain(int argc, wchar_t** argv) {
    int depth = argc > 3 ? _wtoi(argv[3]) : 0;

    if (depth <= 0) {
        printf("see deep.c\n");
        return 2;
    }

    if (!wcscmp(argv[1], L"make"))
        make(argv[2], depth);
    else if (!wcscmp(argv[1], L"id") && argc > 4 && wcslen(argv[4]) == 32)
        check(open_by_id(argv[2], argv[4]), argv[2], depth);
    else if (!wcscmp(argv[1], L"path"))
        check(open_bottom(argv[2], depth, GENERIC_READ, OPEN_EXISTING), argv[2], depth);
    else if (!wcscmp(argv[1], L"change")) {
        HANDLE h = open_bottom(argv[2], depth, GENERIC_WRITE, OPEN_EXISTING);

        write_text(h, "somewhere");
        CloseHandle(h);
    } else if (!wcscmp(argv[1], L"delete"))
        delete_all(argv[2], depth);
    else
        fail("unknown command");

    printf("ALL GOOD\n");

    return 0;
}
