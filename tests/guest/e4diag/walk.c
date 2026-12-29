// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Lists the tree below a directory in the same way as e4walk on the host.

#include "e4diag.h"
#include <winternl.h>
#include <io.h>
#include <fcntl.h>

#define FILE_STAT_LX_INFORMATION 70
#define UNIX_EPOCH 116444736000000000LL // in units of 100 ns since 1601, as used by Windows
#define TICKS 10000000 // per second

typedef struct {
    LARGE_INTEGER id;
    LARGE_INTEGER creation_time;
    LARGE_INTEGER access_time;
    LARGE_INTEGER write_time;
    LARGE_INTEGER change_time;
    LARGE_INTEGER allocated;
    LARGE_INTEGER size;
    ULONG attributes;
    ULONG reparse_tag;
    ULONG links;
    ACCESS_MASK access;
    ULONG flags;
    ULONG uid;
    ULONG gid;
    ULONG mode;
    ULONG major;
    ULONG minor;
} unix_stat;

static int errors;

static void walk_folder(const wchar_t* folder, const char* relative);

static char get_type(ULONG mode) {
    switch (mode & 0170000) {
        case 0100000:
            return 'f';
        case 0040000:
            return 'd';
        case 0120000:
            return 'l';
        case 0020000:
            return 'c';
        case 0060000:
            return 'b';
        case 0010000:
            return 'p';
        case 0140000:
            return 's';
        default:
            return '?';
    }
}

static wchar_t* join(const wchar_t* folder, const wchar_t* name) {
    size_t length = wcslen(folder) + wcslen(name) + 2;
    wchar_t* path = malloc(length * sizeof(wchar_t));

    swprintf(path, length, L"%ls\\%ls", folder, name);

    return path;
}

static HANDLE open_entry(const wchar_t* path, const char* relative, unix_stat* stat) {
    HANDLE h = CreateFileW(path, FILE_READ_ATTRIBUTES | FILE_READ_EA | SYNCHRONIZE,
                           FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING,
                           FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OPEN_REPARSE_POINT, NULL);
    IO_STATUS_BLOCK iosb;
    NTSTATUS status;

    if (h == INVALID_HANDLE_VALUE) {
        fprintf(stderr, "opening %s: error %lu\n", relative, GetLastError());

        return h;
    }

    status = NtQueryInformationFile(h, &iosb, stat, sizeof(*stat), (FILE_INFORMATION_CLASS)FILE_STAT_LX_INFORMATION);

    if (NT_SUCCESS(status))
        return h;

    fprintf(stderr, "%s: FileStatLxInformation: %08lx\n", relative, (ULONG)status);
    CloseHandle(h);

    return INVALID_HANDLE_VALUE;
}

static void print_time(LONGLONG time) {
    LONGLONG ticks = time - UNIX_EPOCH;
    LONGLONG seconds = ticks / TICKS - (ticks % TICKS < 0);

    printf("%lld.%09lld", seconds, (ticks - seconds * TICKS) * 100);
}

static bool print_entry(const wchar_t* path, const char* relative) {
    static char contents[20000], attributes[16384];
    unix_stat stat;
    HANDLE h = open_entry(path, relative, &stat);
    char type;

    if (h == INVALID_HANDLE_VALUE)
        return false;

    type = get_type(stat.mode);

    strcpy(contents, "-");

    if (type == 'f')
        describe_contents(path, contents, sizeof(contents));
    else if (type == 'l')
        read_link_target(h, contents, sizeof(contents));
    else if (type == 'c' || type == 'b')
        snprintf(contents, sizeof(contents), "%lu,%lu", stat.major, stat.minor);

    describe_attributes(h, attributes, sizeof(attributes));
    CloseHandle(h);

    printf("%s\t%c\t%04lo\t%lu\t%lu\t%llu\t%lld\t%s\t%s\t", relative, type, stat.mode & 07777, stat.uid, stat.gid,
           stat.id.QuadPart, stat.size.QuadPart, contents, attributes);

    print_time(stat.write_time.QuadPart);
    printf("\t%lu\n", stat.links);

    return true;
}

static void visit(const wchar_t* folder, const char* relative, const WIN32_FIND_DATAW* entry) {
    char name[1024], path[8192];
    wchar_t* full;

    if (!wcscmp(entry->cFileName, L".") || !wcscmp(entry->cFileName, L".."))
        return;

    convert_name(entry->cFileName, wcslen(entry->cFileName), name);
    snprintf(path, sizeof(path), "%s%s%s", relative, *relative ? "/" : "", name);

    full = join(folder, entry->cFileName);

    if (!print_entry(full, path))
        errors++;
    else if ((entry->dwFileAttributes & (FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT)) ==
             FILE_ATTRIBUTE_DIRECTORY)
        walk_folder(full, path);

    free(full);
}

static void walk_folder(const wchar_t* folder, const char* relative) {
    wchar_t* pattern = join(folder, L"*");
    WIN32_FIND_DATAW entry;
    HANDLE find = FindFirstFileExW(pattern, FindExInfoBasic, &entry, FindExSearchNameMatch, NULL,
                                   FIND_FIRST_EX_LARGE_FETCH);

    free(pattern);

    if (find != INVALID_HANDLE_VALUE) {
        do
            visit(folder, relative, &entry);
        while (FindNextFileW(find, &entry));
    }

    if (GetLastError() != ERROR_NO_MORE_FILES) {
        fprintf(stderr, "listing %ls: error %lu\n", folder, GetLastError());

        errors++;
    }

    if (find != INVALID_HANDLE_VALUE)
        FindClose(find);
}

int walk(const wchar_t* root) {
    size_t length = wcslen(root) + 8;
    wchar_t* path = malloc(length * sizeof(wchar_t));

    _setmode(_fileno(stdout), _O_BINARY);

    // With \\?\ names are used as they are, including trailing dots and spaces, and can be longer
    // than MAX_PATH.
    swprintf(path, length, L"\\\\?\\%ls", root);

    while (wcslen(path) > 4 && path[wcslen(path) - 1] == L'\\')
        path[wcslen(path) - 1] = 0;

    walk_folder(path, "");
    free(path);
    fflush(stdout);

    return errors ? OTHER_ERROR : 0;
}
