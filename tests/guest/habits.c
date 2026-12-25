/* SPDX-License-Identifier: LGPL-2.1-or-later
 * Copyright (C) 2026 Dénes Tornyi */

/* What programs take for granted of a file system, one small check each, for test F37: who may read a
 * new file, when a file's times change, what may be replaced, what a zeroed range reads as.
 *
 *   habits <directory> [acl] [streams] [sparse] [posix] [hidden] [clock] [linknames] [@first-last]    the words name what the file system has,
 *   @first-last (from 0) runs only some of the checks
 *
 * Prints "OK <check>" or "BAD <check>: <why>" for each, and HABITS_DONE at the end.
 */

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winioctl.h>
#include <winternl.h>
#include <sddl.h>
#include <aclapi.h>
#include <stdarg.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define SECOND 10000000LL
#define MB (1u << 20)
#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

/* newer than some MinGW headers */
#define INFO_DISPOSITION_EX 21
#define INFO_RENAME_EX 22
#define DISPOSE_DELETE 0x01
#define DISPOSE_POSIX 0x02
#define DISPOSE_IGNORE_READONLY 0x10
#define RENAME_REPLACE 0x01
#define RENAME_POSIX 0x02
#define REPARSE_HEADER 8 /* of the tags that are Microsoft's own */
#define INFO_EXTD_DIRECTORY 19
#define NT_NAME 9
#define NT_RENAME 10
#define NT_LINK 11
#define NT_LINKS 46
#define NT_LINK_IDS 62

/* (winternl.h leaves them out) */
NTSTATUS NTAPI NtSetEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG);
NTSTATUS NTAPI NtQueryEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, BOOLEAN, PVOID, ULONG, PULONG, BOOLEAN);

typedef struct {
    DWORD Flags;
    HANDLE RootDirectory;
    DWORD FileNameLength;
    WCHAR FileName[MAX_PATH];
} rename_info;

static const wchar_t* dir;
static const char* check;
static bool bad;

static void wrong(const char* fmt, ...) {
    va_list ap;

    if (!bad)
        printf("BAD %s:", check);

    printf(" ");
    va_start(ap, fmt);
    vprintf(fmt, ap);
    va_end(ap);
    printf(";");

    bad = true;
}

static const wchar_t* in_dir(const wchar_t* name) {
    static wchar_t buf[8][MAX_PATH];
    static int n;
    wchar_t* p = buf[n++ % 8];

    _snwprintf(p, MAX_PATH, L"%ls\\%ls", dir, name);

    p[MAX_PATH - 1] = 0;

    return p;
}

static HANDLE open_as(const wchar_t* name, DWORD access, DWORD share, DWORD disposition, DWORD flags) {
    HANDLE h = CreateFileW(in_dir(name), access, share, NULL, disposition, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        wrong("opening %ls: error %lu", name, GetLastError());

    return h;
}

static void put(HANDLE h, uint64_t off, const void* data, DWORD len) {
    LARGE_INTEGER pos = { .QuadPart = (LONGLONG)off };
    DWORD n = 0;

    if (!SetFilePointerEx(h, pos, NULL, FILE_BEGIN) || !WriteFile(h, data, len, &n, NULL) || n != len)
        wrong("writing at %llu: error %lu", (unsigned long long)off, GetLastError());
}

static bool holds(HANDLE h, uint64_t off, const void* data, DWORD len) {
    LARGE_INTEGER pos = { .QuadPart = (LONGLONG)off };
    char* buf = calloc(1, len);
    DWORD n = 0;
    bool same;

    if (!SetFilePointerEx(h, pos, NULL, FILE_BEGIN) || !ReadFile(h, buf, len, &n, NULL))
        wrong("reading at %llu: error %lu", (unsigned long long)off, GetLastError());

    same = n == len && !memcmp(buf, data, len);

    free(buf);

    return same;
}

static void make(const wchar_t* name, const char* text) {
    HANDLE h = open_as(name, GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    put(h, 0, text, (DWORD)strlen(text));
    CloseHandle(h);
}

static bool says(const wchar_t* name, const char* text) {
    HANDLE h = open_as(name, GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    LARGE_INTEGER size = { 0 };
    bool same;

    GetFileSizeEx(h, &size);

    same = size.QuadPart == (LONGLONG)strlen(text) && holds(h, 0, text, (DWORD)strlen(text));

    CloseHandle(h);

    return same;
}

static LONGLONG now(void) {
    FILETIME ft;

    GetSystemTimePreciseAsFileTime(&ft);

    return ((LONGLONG)ft.dwHighDateTime << 32) | ft.dwLowDateTime;
}

static LONGLONG written(HANDLE h) {
    FILE_BASIC_INFO b = { 0 };

    if (!GetFileInformationByHandleEx(h, FileBasicInfo, &b, sizeof(b)))
        wrong("asking for the times: error %lu", GetLastError());

    return b.LastWriteTime.QuadPart;
}

static LONGLONG written_by_name(const wchar_t* name) {
    HANDLE h = open_as(name, FILE_READ_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);
    LONGLONG t = written(h);

    CloseHandle(h);

    return t;
}

/* ---- times ---- */

/* a write that doesn't change the size shows in the file's time at once, not when the cache is written */
static void time_of_a_write(void) {
    LONGLONG before;
    HANDLE h;

    make(L"time1", "0123456789");

    h = open_as(L"time1", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    put(h, 0, "a", 1);

    before = written(h);

    Sleep(300);
    put(h, 2, "b", 1);

    if (written(h) == before)
        wrong("the write time is the same after a write");

    CloseHandle(h);

    if (written_by_name(L"time1") == before)
        wrong("the write time is the same after the file was closed");
}

/* and stays that of the write when the cache reaches the disk later */
static void time_after_the_cache(void) {
    LONGLONG t, last, later;
    HANDLE h;

    make(L"time2", "0123456789");
    Sleep(1500);

    h = open_as(L"time2", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    put(h, 0, "a", 1);
    put(h, 2, "b", 1);

    last = now();

    CloseHandle(h);

    t = written_by_name(L"time2");

    Sleep(8000);

    later = written_by_name(L"time2");

    if (later != t)
        wrong("the write time moved by %lld ms while nobody wrote", (later - t) / 10000);

    if (later > last + SECOND || later < last - SECOND)
        wrong("the write time is %lld ms from the last write", (later - last) / 10000);
}

/* an unpacker's or a copier's file keeps the time it was given, whoever's handle gave it */
static void time_given_by_another_handle(void) {
    FILETIME given = { .dwLowDateTime = 0x12340000, .dwHighDateTime = 0x01D00000 };
    LONGLONG want = ((LONGLONG)given.dwHighDateTime << 32) | given.dwLowDateTime, got;
    HANDLE h, h2;

    make(L"time3", "0123456789");

    h = open_as(L"time3", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    put(h, 0, "a", 1);
    put(h, 2, "b", 1);
    CloseHandle(h);

    h2 = open_as(L"time3", FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

    if (!SetFileTime(h2, NULL, NULL, &given))
        wrong("SetFileTime: error %lu", GetLastError());

    CloseHandle(h2);
    Sleep(8000);

    got = written_by_name(L"time3");

    if (llabs(got - want) > 2 * SECOND)
        wrong("the file's time is %lld s from the one it was given", (got - want) / SECOND);
}

/* the same with both handles open at once, and the cache begun by a third */
static void time_given_while_open(void) {
    FILETIME given = { .dwLowDateTime = 0x12340000, .dwHighDateTime = 0x01D00000 };
    LONGLONG want = ((LONGLONG)given.dwHighDateTime << 32) | given.dwLowDateTime, got;
    HANDLE reader, h, h2;
    char c;
    DWORD n;

    make(L"time4", "0123456789");

    reader = open_as(L"time4", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    ReadFile(reader, &c, 1, &n, NULL);

    h = open_as(L"time4", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    put(h, 0, "a", 1);
    put(h, 2, "b", 1);

    h2 = open_as(L"time4", FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

    if (!SetFileTime(h2, NULL, NULL, &given))
        wrong("SetFileTime: error %lu", GetLastError());

    CloseHandle(h2);
    Sleep(8000);

    got = written(reader);

    if (llabs(got - want) > 2 * SECOND)
        wrong("the file's time is %lld s from the one it was given, with the writer's handle open",
              (got - want) / SECOND);

    CloseHandle(h);
    CloseHandle(reader);

    got = written_by_name(L"time4");

    if (llabs(got - want) > 2 * SECOND)
        wrong("the file's time is %lld s from the one it was given, after the writer closed the file",
              (got - want) / SECOND);
}

/* a file that stays open long after its last write (a log) was written then, not when it was closed */
static void time_of_a_long_open_file(void) {
    LONGLONG last, got;
    HANDLE h;

    make(L"time5", "0123456789");

    h = open_as(L"time5", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    put(h, 0, "a", 1);
    put(h, 2, "b", 1);

    last = now();

    Sleep(6000);
    CloseHandle(h);

    got = written_by_name(L"time5");

    if (llabs(got - last) > SECOND)
        wrong("the write time is %lld ms from the last write", (got - last) / 10000);
}

/* what is done now isn't from the future, nor from before it was done, by the clock that programs read */
static void times_by_the_clock(void) {
    static const char* const names[] = { "creation", "access", "write", "change" };

    for (int i = 0; i < 300; i++) {
        FILE_BASIC_INFO b = { 0 };
        FILETIME before, after;
        LONGLONG from, to;
        HANDLE h;

        DeleteFileW(in_dir(L"time6"));
        GetSystemTimeAsFileTime(&before);

        h = open_as(L"time6", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_NEW, 0);

        put(h, 0, "a", 1);

        if (!GetFileInformationByHandleEx(h, FileBasicInfo, &b, sizeof(b)))
            wrong("asking for the times: error %lu", GetLastError());

        GetSystemTimeAsFileTime(&after);
        CloseHandle(h);

        from = ((LONGLONG)before.dwHighDateTime << 32) | before.dwLowDateTime;
        to = ((LONGLONG)after.dwHighDateTime << 32) | after.dwLowDateTime;
        LONGLONG times[] = { b.CreationTime.QuadPart, b.LastAccessTime.QuadPart, b.LastWriteTime.QuadPart,
                             b.ChangeTime.QuadPart };

        for (int k = 0; k < 4; k++)
            if (times[k] < from || times[k] > to) {
                wrong("file %d: the %s time is %lld us %s", i, names[k],
                      (times[k] > to ? times[k] - to : from - times[k]) / 10,
                      times[k] > to ? "ahead of the clock" : "before the file was made");

                return;
            }
    }
}

/* ---- replacing and deleting ---- */

static bool rename_to(HANDLE h, const wchar_t* name, DWORD flags) {
    rename_info ri = { .Flags = flags };

    wcscpy(ri.FileName, in_dir(name));

    ri.FileNameLength = (DWORD)(wcslen(ri.FileName) * sizeof(WCHAR));

    /* (FAT and exFAT know only the old way, without flags) */
    return SetFileInformationByHandle(h, flags ? INFO_RENAME_EX : FileRenameInfo, &ri, sizeof(ri));
}

/* a program's open file isn't replaced under it, unless it allowed that (FILE_SHARE_DELETE) */
static void replace_an_open_file(void) {
    HANDLE h, user;

    make(L"doc", "the document");
    make(L"new", "another");

    user = open_as(L"doc", GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ, OPEN_EXISTING, 0);

    if (MoveFileExW(in_dir(L"new"), in_dir(L"doc"), MOVEFILE_REPLACE_EXISTING)) {
        wrong("MoveFileEx replaced a file that is in use");
        make(L"new", "another");
    }

    h = open_as(L"new", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);

    if (rename_to(h, L"doc", RENAME_REPLACE | RENAME_POSIX))
        wrong("a POSIX rename replaced a file that is in use");

    CloseHandle(h);
    CloseHandle(user);

    if (!says(L"doc", "the document"))
        wrong("the document has other data");

    make(L"new", "another");

    user = open_as(L"doc", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    h = open_as(L"new", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!rename_to(h, L"doc", RENAME_REPLACE | RENAME_POSIX))
        wrong("a POSIX rename over a file whose user allows it: error %lu", GetLastError());

    CloseHandle(h);

    if (!holds(user, 0, "the document", 12))
        wrong("the replaced file's user lost its data");

    CloseHandle(user);

    if (!says(L"doc", "another"))
        wrong("the new file isn't there");
}

/* what rm -r, git and package managers use for read-only files */
static void delete_read_only(void) {
    DWORD flags = DISPOSE_DELETE | DISPOSE_POSIX | DISPOSE_IGNORE_READONLY;
    HANDLE h;

    make(L"readonly", "x");
    SetFileAttributesW(in_dir(L"readonly"), FILE_ATTRIBUTE_READONLY);

    if (DeleteFileW(in_dir(L"readonly")))
        wrong("DeleteFile deleted a read-only file");

    h = open_as(L"readonly", DELETE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!SetFileInformationByHandle(h, INFO_DISPOSITION_EX, &flags, sizeof(flags)))
        wrong("deleting it whatever its attribute: error %lu", GetLastError());

    CloseHandle(h);

    if (GetFileAttributesW(in_dir(L"readonly")) != INVALID_FILE_ATTRIBUTES)
        wrong("it is still there");
}

/* a file can become a hidden one when it is overwritten; a hidden one isn't overwritten by accident */
static void overwrite_hidden(void) {
    HANDLE h;

    make(L"hide", "x");

    h = open_as(L"hide", GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, FILE_ATTRIBUTE_HIDDEN);

    CloseHandle(h);

    if (!(GetFileAttributesW(in_dir(L"hide")) & FILE_ATTRIBUTE_HIDDEN))
        wrong("the file isn't hidden");

    h = CreateFileW(in_dir(L"hide"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, 0, NULL);

    if (h != INVALID_HANDLE_VALUE) {
        wrong("a hidden file was overwritten by one that isn't");
        CloseHandle(h);
    }
}

/* Windows sets these two itself: from a caller they mean nothing, and a plain file must stay readable */
static void attributes_of_others(void) {
    FILE_BASIC_INFO b = { .FileAttributes = FILE_ATTRIBUTE_ARCHIVE | FILE_ATTRIBUTE_REPARSE_POINT |
                          FILE_ATTRIBUTE_SPARSE_FILE };

    HANDLE h;
    DWORD atts;

    make(L"atts", "plain");

    h = open_as(L"atts", FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

    SetFileInformationByHandle(h, FileBasicInfo, &b, sizeof(b));
    CloseHandle(h);

    atts = GetFileAttributesW(in_dir(L"atts"));

    if (atts & (FILE_ATTRIBUTE_REPARSE_POINT | FILE_ATTRIBUTE_SPARSE_FILE))
        wrong("a plain file has attributes %lx", atts);

    if (!says(L"atts", "plain"))
        wrong("its data is gone");
}

/* ---- ranges of zeros ---- */

static bool zero(HANDLE h, uint64_t from, uint64_t to) {
    FILE_ZERO_DATA_INFORMATION z = { .FileOffset.QuadPart = (LONGLONG)from, .BeyondFinalZero.QuadPart = (LONGLONG)to };
    DWORD n;

    return DeviceIoControl(h, FSCTL_SET_ZERO_DATA, &z, sizeof(z), NULL, 0, &n, NULL);
}

/* more than 32 bits' worth of zeros: nothing of what was there may still be in the cache */
static void zero_a_long_range(void) {
    static const uint64_t at[] = { 0, 1ull << 30, 4097ull * MB, 4600ull * MB, 5000ull * MB };
    static char old[4096], none[4096];
    HANDLE h = open_as(L"zeros", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);
    DWORD n;

    memset(old, 'x', sizeof(old));

    if (!DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &n, NULL))
        wrong("FSCTL_SET_SPARSE: error %lu", GetLastError());

    for (size_t i = 0; i < sizeof(at) / sizeof(at[0]); i++) {
        put(h, at[i], old, sizeof(old));

        if (!holds(h, at[i], old, sizeof(old)))
            wrong("%llu MB doesn't hold what was written", (unsigned long long)(at[i] / MB));
    }

    if (!zero(h, 0, 4900ull * MB))
        wrong("FSCTL_SET_ZERO_DATA: error %lu", GetLastError());

    for (size_t i = 0; i < sizeof(at) / sizeof(at[0]); i++)
        if (!holds(h, at[i], at[i] < 4900ull * MB ? none : old, sizeof(old)))
            wrong("%llu MB holds the wrong data", (unsigned long long)(at[i] / MB));

    CloseHandle(h);
    DeleteFileW(in_dir(L"zeros"));
}

/* a range zeroed under a mapped view: refused, or zeros for everyone */
static void zero_a_mapped_range(void) {
    static char old[4096], none[4096];
    HANDLE h = open_as(L"mapped", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0), map;
    volatile char* view;

    memset(old, 'x', sizeof(old));

    for (unsigned i = 0; i < 64; i++)
        put(h, i * 4096ull, old, sizeof(old));

    map = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL);
    view = map ? MapViewOfFile(map, FILE_MAP_WRITE, 0, 0, 0) : NULL;

    if (!view) {
        wrong("mapping the file: error %lu", GetLastError());
        CloseHandle(h);

        return;
    }

    if (view[8 * 4096] != 'x' || view[20 * 4096] != 'x')
        wrong("the view doesn't show the file");

    if (zero(h, 4 * 4096, 16 * 4096)) {
        if (view[8 * 4096])
            wrong("the view shows the old data");

        if (!holds(h, 8 * 4096, none, sizeof(none)))
            wrong("a read gets the old data");

        view[8 * 4096 + 1] = 'y';
    } else if (GetLastError() != ERROR_USER_MAPPED_FILE)
        wrong("FSCTL_SET_ZERO_DATA: error %lu", GetLastError());

    view[20 * 4096] = 'z';

    FlushViewOfFile((const void*)view, 0);
    UnmapViewOfFile((const void*)view);
    CloseHandle(map);
    CloseHandle(h);

    h = open_as(L"mapped", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING);

    CloseHandle(h);
}

/* a copy of a sparse file is made of these: they have to name all data, also what only the cache has */
static void ranges_of_a_sparse_file(void) {
    static const uint64_t at[] = { 0, 10 * MB, 30 * MB, 31 * MB, 50 * MB };
    static char page[4096];
    FILE_ALLOCATED_RANGE_BUFFER q, r;
    unsigned seen = 0, rounds = 0;
    DWORD n;
    HANDLE h = open_as(L"sparse", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);
    LARGE_INTEGER size = { .QuadPart = 64 * MB };

    DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &n, NULL);
    SetFilePointerEx(h, size, NULL, FILE_BEGIN);
    SetEndOfFile(h);
    memset(page, 's', sizeof(page));

    for (size_t i = 0; i < 5; i++)
        put(h, at[i], page, sizeof(page));

    /* one at a time, each time from the end of the last one on */
    q.FileOffset.QuadPart = 0;
    q.Length.QuadPart = 64 * MB;

    for (;;) {
        bool all = DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, &q, sizeof(q), &r, sizeof(r), &n, NULL);

        if (!all && GetLastError() != ERROR_MORE_DATA) {
            wrong("FSCTL_QUERY_ALLOCATED_RANGES: error %lu", GetLastError());

            break;
        }

        if (n) {
            for (size_t i = 0; i < 5; i++)
                if (r.FileOffset.QuadPart <= (LONGLONG)at[i] &&
                    r.FileOffset.QuadPart + r.Length.QuadPart >= (LONGLONG)(at[i] + sizeof(page)))
                    seen |= 1u << i;

            q.FileOffset.QuadPart = r.FileOffset.QuadPart + r.Length.QuadPart;
            q.Length.QuadPart = 64 * MB - q.FileOffset.QuadPart;
        }

        if (all || !n || ++rounds > 100)
            break;
    }

    if (seen != 31)
        wrong("the ranges leave out data (seen %x of 1f)", seen);

    /* only what was asked for */
    q.FileOffset.QuadPart = 20 * MB;
    q.Length.QuadPart = 5 * MB;

    if (!DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, &q, sizeof(q), &r, sizeof(r), &n, NULL) || n)
        wrong("a hole has ranges (error %lu, %lu bytes)", GetLastError(), n);

    CloseHandle(h);
}

/* pointers that are none: an error, not a crash, and nothing written there */
/* zeroing goes no further than the file, which keeps its length */
static void zero_past_the_end(void) {
    static const struct {
        DWORD size;
        uint64_t from, to;
        bool compressed;
    } cases[] = {
        { 100, 50, 16 * MB, false },
        { 100, 0, 100, false },
        { 5000, 4500, 1ull << 40, false },
        { 3 * MB + 100, 3 * MB + 10, 3 * MB + 300000, false },
        { 3 * MB + 100, 12345, 1ull << 33, false },
        { 200100, 200000, 700000, true },
        { 200100, 70000, 200100, true },
    };

    char* data = malloc(3 * MB + 100);

    for (size_t i = 0; i < sizeof(cases) / sizeof(cases[0]); i++) {
        FILE_ZERO_DATA_INFORMATION zi = { { .QuadPart = (LONGLONG)cases[i].from },
                                          { .QuadPart = (LONGLONG)cases[i].to } };

        USHORT format = COMPRESSION_FORMAT_DEFAULT;
        LARGE_INTEGER size = { 0 };
        DWORD n;
        HANDLE h = open_as(L"past the end", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

        if (cases[i].compressed)
            DeviceIoControl(h, FSCTL_SET_COMPRESSION, &format, sizeof(format), NULL, 0, &n, NULL);

        DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &n, NULL);
        memset(data, 'z', cases[i].size);
        put(h, 0, data, cases[i].size);
        FlushFileBuffers(h);

        if (!DeviceIoControl(h, FSCTL_SET_ZERO_DATA, &zi, sizeof(zi), NULL, 0, &n, NULL))
            wrong("case %u: error %lu", (unsigned)i, GetLastError());

        memset(data + cases[i].from, 0, cases[i].size - (size_t)cases[i].from);

        if (!GetFileSizeEx(h, &size) || size.QuadPart != cases[i].size)
            wrong("case %u: the file has %lld bytes", (unsigned)i, size.QuadPart);
        else if (!holds(h, 0, data, cases[i].size))
            wrong("case %u: other contents", (unsigned)i);

        /* what comes behind the old end reads as zeros */
        size.QuadPart = cases[i].size + 20000;

        SetFilePointerEx(h, size, NULL, FILE_BEGIN);
        SetEndOfFile(h);
        memset(data, 0, 20000);

        if (!holds(h, cases[i].size, data, 20000))
            wrong("case %u: no zeros behind the old end", (unsigned)i);

        CloseHandle(h);
    }

    free(data);
}

static void wild_pointers(void) {
    static const uintptr_t addr[] = { 0x10, 0x7FFF00000000, 0xFFFFF78000000000, 0xFFFF800000000000,
                                      0xFFFFFFFFFFFFF000 };

    FILE_ALLOCATED_RANGE_BUFFER q = { .Length.QuadPart = MB };
    STARTING_VCN_INPUT_BUFFER vcn = { 0 };
    char out[512];
    DWORD n;
    HANDLE h;

    make(L"wild", "0123456789");

    h = open_as(L"wild", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    for (size_t i = 0; i < sizeof(addr) / sizeof(addr[0]); i++) {
        void* p = (void*)addr[i];

        if (DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, &q, sizeof(q), p, 4096, &n, NULL))
            wrong("the ranges were written to %p", p);

        if (DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, p, sizeof(q), out, sizeof(out), &n, NULL))
            wrong("a question was read from %p", p);

        if (DeviceIoControl(h, FSCTL_GET_RETRIEVAL_POINTERS, &vcn, sizeof(vcn), p, 4096, &n, NULL))
            wrong("the extents were written to %p", p);

        if (DeviceIoControl(h, FSCTL_GET_RETRIEVAL_POINTERS, p, sizeof(vcn), out, sizeof(out), &n, NULL))
            wrong("a VCN was read from %p", p);
    }

    CloseHandle(h);
}

/* ---- copies ---- */

static void fill(HANDLE h, unsigned pages, char c) {
    static char page[4096];

    memset(page, c, sizeof(page));

    for (unsigned i = 0; i < pages; i++)
        put(h, i * 4096ull, page, sizeof(page));
}

static void all_is(HANDLE h, unsigned from, unsigned to, char c, const char* what) {
    static char page[4096];

    memset(page, c, sizeof(page));

    for (unsigned i = from; i < to; i++) {
        if (!holds(h, i * 4096ull, page, sizeof(page))) {
            wrong("%s holds something else than was written, from page %u on", what, i);

            return;
        }
    }
}

/* a copy holds what the file holds, also what only the cache knows of (Windows clones blocks where it can) */
static void copy_of_a_file_being_written(void) {
    DWORD flags = 0;
    wchar_t root[MAX_PATH];
    HANDLE src, dst;

    src = open_as(L"src", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    fill(src, 64, 'a');
    FlushFileBuffers(src);
    fill(src, 64, 'b');

    if (!CopyFileW(in_dir(L"src"), in_dir(L"copy"), FALSE))
        wrong("CopyFile: error %lu", GetLastError());

    dst = open_as(L"copy", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    all_is(dst, 0, 64, 'b', "the copy");
    CloseHandle(dst);

    GetVolumePathNameW(dir, root, MAX_PATH);
    GetVolumeInformationW(root, NULL, 0, NULL, NULL, &flags, NULL, 0);

    if (flags & FILE_SUPPORTS_BLOCK_REFCOUNTING) {
        DUPLICATE_EXTENTS_DATA d = { .FileHandle = src, .SourceFileOffset.QuadPart = 0,
                                     .TargetFileOffset.QuadPart = 8 * 4096,
                                     .ByteCount.QuadPart = 32 * 4096 };

        DWORD n;

        dst = open_as(L"clone", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

        fill(dst, 64, 'x');
        FlushFileBuffers(dst);
        fill(dst, 64, 'y');
        fill(src, 64, 'c');

        if (!DeviceIoControl(dst, FSCTL_DUPLICATE_EXTENTS_TO_FILE, &d, sizeof(d), NULL, 0, &n, NULL))
            wrong("FSCTL_DUPLICATE_EXTENTS_TO_FILE: error %lu", GetLastError());

        all_is(dst, 0, 8, 'y', "the target before the clone");
        all_is(dst, 8, 40, 'c', "the clone");
        all_is(dst, 40, 64, 'y', "the target after the clone");
        CloseHandle(dst);
    }

    CloseHandle(src);
}

/* what a file held before someone emptied it doesn't come back when it grows, also not from the cache */
static void emptied_while_open(void) {
    HANDLE h = open_as(L"emptied", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0), other;
    OVERLAPPED at = { .Offset = 60 * 4096 };
    DWORD n;

    fill(h, 64, 'a');

    other = open_as(L"emptied", GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    if (GetFileSize(h, NULL) != 0)
        wrong("the emptied file has %lu bytes", GetFileSize(h, NULL));

    if (!WriteFile(h, "b", 1, &n, &at))
        wrong("writing to it: error %lu", GetLastError());

    all_is(h, 0, 60, 0, "the emptied file");
    CloseHandle(other);
    CloseHandle(h);
}

/* a folder isn't a volume of its own (asked for its volume's name, it must not give it) */
static void volume_of_a_folder(void) {
    wchar_t root[MAX_PATH];

    CreateDirectoryW(in_dir(L"folder"), NULL);
    make(L"folder\\file", "file");

    if (!GetVolumePathNameW(in_dir(L"folder\\file"), root, MAX_PATH) || wcslen(root) != 3)
        wrong("a file is on the volume %ls: error %lu", root, GetLastError());

    if (!GetVolumePathNameW(in_dir(L"folder"), root, MAX_PATH) || wcslen(root) != 3)
        wrong("a folder is on the volume %ls: error %lu", root, GetLastError());
}

/* ---- streams ---- */

static int streams_seen(HANDLE h, const wchar_t* name) {
    static uint64_t buf[1024];
    FILE_STREAM_INFO* s = (FILE_STREAM_INFO*)buf;
    int n = 0;

    if (!GetFileInformationByHandleEx(h, FileStreamInfo, buf, sizeof(buf))) {
        wrong("listing the streams: error %lu", GetLastError());

        return 0;
    }

    for (;;) {
        if (!name ||
            (s->StreamNameLength == wcslen(name) * sizeof(WCHAR) && !memcmp(s->StreamName, name, s->StreamNameLength)))
            n++;

        if (!s->NextEntryOffset)
            return n;

        s = (FILE_STREAM_INFO*)((char*)s + s->NextEntryOffset);
    }
}

static void streams_of_a_file(void) {
    HANDLE h;

    make(L"str", "file");
    make(L"str:one", "first");
    make(L"str:two", "second");

    h = open_as(L"str:one", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    if (streams_seen(h, NULL) != 3 || streams_seen(h, L":two:$DATA") != 1)
        wrong("a stream's handle shows %d streams of the file's 3", streams_seen(h, NULL));

    if (!zero(h, 1, 3))
        wrong("zeroing a part of a stream: error %lu", GetLastError());
    else if (!holds(h, 0, "f\0\0st", 5))
        wrong("the zeroed part of a stream isn't zeros");

    CloseHandle(h);

    if (!says(L"str:two:$data", "second") || !says(L"str::$data", "file"))
        wrong("the names with a small $data");

    DeleteFileW(in_dir(L"str")); /* the host wouldn't know what to compare the streams with */
}

/* names that a driver may want for itself: refused, or a stream like any other */
/* The cache writes streams out later, and tells the file system their sizes then. Neither is a change of the file. */
static void time_after_a_stream(void) {
    enum { FILES = 60, SIZE = 5000 };
    static char data[SIZE];
    LONGLONG then = now() - 1000 * SECOND;
    unsigned times = 0, sizes = 0;
    wchar_t name[32];

    memset(data, 's', SIZE);

    for (unsigned i = 0; i < FILES; i++) {
        FILE_BASIC_INFO info = { .LastWriteTime.QuadPart = then + i };
        HANDLE h;

        swprintf(name, 32, L"after%u", i);
        make(name, "file");
        swprintf(name, 32, L"after%u:stream", i);

        h = open_as(name, GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

        put(h, 0, data, SIZE - i);
        CloseHandle(h);
        swprintf(name, 32, L"after%u", i);

        h = open_as(name, FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

        if (!SetFileInformationByHandle(h, FileBasicInfo, &info, sizeof(info)))
            wrong("setting the time: error %lu", GetLastError());

        CloseHandle(h);
    }

    Sleep(8000);

    for (unsigned i = 0; i < FILES; i++) {
        LARGE_INTEGER size;
        HANDLE h;

        swprintf(name, 32, L"after%u", i);

        times += written_by_name(name) / 10000 != (then + i) / 10000; /* (in ms) */

        swprintf(name, 32, L"after%u:stream", i);

        h = open_as(name, GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
        sizes += !GetFileSizeEx(h, &size) || size.QuadPart != SIZE - i;

        CloseHandle(h);
        swprintf(name, 32, L"after%u", i);
        DeleteFileW(in_dir(name)); /* (as in streams_of_a_file) */
    }

    if (times || sizes)
        wrong("seconds after a stream was written, %u of %u files have another write time than was set, %u streams another size", times, FILES, sizes);
}

static void stream_names(void) {
    static const wchar_t* const names[] = { L"DOSATTRIB", L"EA", L"reparse", L"casesensitive" };

    for (size_t i = 0; i < sizeof(names) / sizeof(names[0]); i++) {
        rename_info ri = { 0 };
        wchar_t whole[64];
        HANDLE h;
        bool done;

        make(L"own", "file");
        SetFileAttributesW(in_dir(L"own"), FILE_ATTRIBUTE_HIDDEN);
        make(L"own:s", "stream");

        h = open_as(L"own:s", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);

        _snwprintf(ri.FileName, MAX_PATH, L":%ls", names[i]);

        ri.FileNameLength = (DWORD)(wcslen(ri.FileName) * sizeof(WCHAR));
        done = SetFileInformationByHandle(h, INFO_RENAME_EX, &ri, sizeof(ri));

        CloseHandle(h);
        _snwprintf(whole, 64, L"own:%ls", done ? names[i] : L"s");

        if (!says(whole, "stream"))
            wrong("%ls doesn't hold the stream", whole);

        if ((GetFileAttributesW(in_dir(L"own")) & ~FILE_ATTRIBUTE_ARCHIVE) != FILE_ATTRIBUTE_HIDDEN)
            wrong("the attributes are %lx after a stream became %ls", GetFileAttributesW(in_dir(L"own")), names[i]);

        SetFileAttributesW(in_dir(L"own"), FILE_ATTRIBUTE_NORMAL);
        DeleteFileW(in_dir(L"own"));
    }
}

/* ---- access ---- */

static HANDLE create_with(const wchar_t* name, const wchar_t* sddl, DWORD access, bool folder) {
    SECURITY_ATTRIBUTES sa = { .nLength = sizeof(sa) };
    HANDLE h = INVALID_HANDLE_VALUE;

    if (!ConvertStringSecurityDescriptorToSecurityDescriptorW(sddl, SDDL_REVISION_1, &sa.lpSecurityDescriptor, NULL)) {
        wrong("%ls: error %lu", sddl, GetLastError());

        return h;
    }

    if (folder) {
        if (!CreateDirectoryW(in_dir(name), &sa))
            wrong("creating %ls: error %lu", name, GetLastError());
    } else if ((h = CreateFileW(in_dir(name), access, SHARE_ALL, &sa, CREATE_NEW, 0, NULL)) == INVALID_HANDLE_VALUE)
        wrong("creating %ls: error %lu", name, GetLastError());

    LocalFree(sa.lpSecurityDescriptor);

    return h;
}

static void acl_is(const wchar_t* name, const wchar_t* want) {
    static uint64_t sd[512];
    wchar_t* text = NULL;
    DWORD n;

    /* GetNamedSecurityInfo would tidy it up */
    if (!GetFileSecurityW(in_dir(name), DACL_SECURITY_INFORMATION, sd, sizeof(sd), &n)) {
        wrong("reading the ACL of %ls: error %lu", name, GetLastError());

        return;
    }

    ConvertSecurityDescriptorToStringSecurityDescriptorW(sd, SDDL_REVISION_1, DACL_SECURITY_INFORMATION, &text, NULL);

    if (wcscmp(text, want))
        wrong("%ls has %ls instead of %ls", name, text, want);

    LocalFree(text);
}

/* lets everybody at a file or a folder of the checks again, so that the test can read and delete it */
static void unlock(const wchar_t* name) {
    PSECURITY_DESCRIPTOR sd;

    ConvertStringSecurityDescriptorToSecurityDescriptorW(L"D:P(A;OICI;FA;;;WD)", SDDL_REVISION_1, &sd, NULL);

    if (!SetFileSecurityW(in_dir(name), DACL_SECURITY_INFORMATION, sd))
        wrong("unlocking %ls: error %lu", name, GetLastError());

    LocalFree(sd);
}

/* a file made with an ACL has that one, not also what its folder hands down */
static void acl_of_a_new_file(void) {
    static const wchar_t* const given[][2] = {
        { L"D:(A;;FA;;;BA)", L"D:(A;;FA;;;BA)" },
        { L"D:P(A;;FA;;;BA)", L"D:P(A;;FA;;;BA)" },
        { L"D:AI(A;;FA;;;BA)", L"D:(A;;FA;;;BA)" },
        { L"D:AR(A;;FA;;;BG)", L"D:(A;;FA;;;BG)" },
        { L"O:BA", L"D:AI(A;ID;FA;;;BA)(A;ID;FA;;;SY)(A;ID;0x1200a9;;;BU)" },
    };

    PSECURITY_DESCRIPTOR sd;

    /* a folder that hands its entries down as folders do that Windows' tools made */
    create_with(L"acl", L"D:P(A;OICI;FA;;;BA)", 0, true);
    ConvertStringSecurityDescriptorToSecurityDescriptorW(L"D:PAI(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)(A;OICI;0x1200a9;;;BU)",
                                                         SDDL_REVISION_1, &sd, NULL);

    SetSecurityDescriptorControl(sd, SE_DACL_AUTO_INHERIT_REQ, SE_DACL_AUTO_INHERIT_REQ);

    if (!SetFileSecurityW(in_dir(L"acl"), DACL_SECURITY_INFORMATION, sd))
        wrong("setting the folder's ACL: error %lu", GetLastError());

    LocalFree(sd);
    make(L"acl\\plain", "x");
    acl_is(L"acl\\plain", L"D:AI(A;ID;FA;;;BA)(A;ID;FA;;;SY)(A;ID;0x1200a9;;;BU)");

    for (size_t i = 0; i < sizeof(given) / sizeof(given[0]); i++) {
        wchar_t name[32];

        _snwprintf(name, 32, L"acl\\f%d", (int)i);
        CloseHandle(create_with(name, given[i][0], GENERIC_WRITE, false));
        acl_is(name, given[i][1]);
        unlock(name);
    }

    create_with(L"acl\\folder", L"D:(A;OICI;FA;;;BA)", 0, true);
    acl_is(L"acl\\folder", L"D:(A;OICI;FA;;;BA)");
    make(L"acl\\folder\\file", "x");

    if (GetFileAttributesW(in_dir(L"acl\\folder\\file")) == INVALID_FILE_ATTRIBUTES)
        wrong("a file in it: error %lu", GetLastError());
}

static void privilege(const wchar_t* name, bool on) {
    TOKEN_PRIVILEGES tp = { .PrivilegeCount = 1, .Privileges[0].Attributes = on ? SE_PRIVILEGE_ENABLED : 0 };
    HANDLE token;

    if (!OpenProcessToken(GetCurrentProcess(), TOKEN_ADJUST_PRIVILEGES | TOKEN_QUERY, &token))
        return;

    LookupPrivilegeValueW(NULL, name, &tp.Privileges[0].Luid);
    AdjustTokenPrivileges(token, FALSE, &tp, 0, NULL, NULL);
    CloseHandle(token);
}

/* who may not delete a file may not replace it either */
static void replace_without_the_right(void) {
    HANDLE h;

    privilege(L"SeBackupPrivilege", false);
    privilege(L"SeRestorePrivilege", false);
    /* everybody may add files here, nobody may delete another's */
    create_with(L"drop", L"D:P(A;;0x1200af;;;WD)", 0, true);

    h = create_with(L"drop\\theirs", L"D:P(A;;FR;;;WD)", GENERIC_READ, false);

    CloseHandle(h);

    h = create_with(L"drop\\mine", L"D:P(A;;FA;;;WD)", GENERIC_WRITE | DELETE, false);

    put(h, 0, "mine", 4);

    if (rename_to(h, L"drop\\theirs", RENAME_REPLACE))
        wrong("a file that may not be deleted was replaced");
    else if (GetLastError() != ERROR_ACCESS_DENIED)
        wrong("replacing it: error %lu", GetLastError());

    CloseHandle(h);
    unlock(L"drop");
    unlock(L"drop\\theirs");
}

static bool opens(const wchar_t* name, DWORD access, DWORD flags) {
    HANDLE h = CreateFileW(in_dir(name), access, SHARE_ALL, NULL, OPEN_EXISTING, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return false;

    CloseHandle(h);

    return true;
}

/* who may delete what is in a folder needs no right on the file; a backup reads what its user can't */
static void rights_from_elsewhere(void) {
    HANDLE h;

    privilege(L"SeBackupPrivilege", false);
    privilege(L"SeRestorePrivilege", false);
    create_with(L"mine", L"D:P(A;;FA;;;WD)", 0, true);
    CloseHandle(create_with(L"mine\\closed", L"D:P(D;;FA;;;WD)", GENERIC_WRITE, false));
    CloseHandle(create_with(L"mine\\closed2", L"D:P(D;;FR;;;WD)", GENERIC_WRITE, false));

    if (opens(L"mine\\closed2", GENERIC_READ, 0) || opens(L"mine\\closed2", GENERIC_READ, FILE_FLAG_BACKUP_SEMANTICS))
        wrong("a closed file was opened");

    if (GetFileAttributesW(in_dir(L"mine\\closed2")) == INVALID_FILE_ATTRIBUTES)
        wrong("the attributes of a closed file: error %lu", GetLastError());

    make(L"mine\\new", "new");

    h = open_as(L"mine\\new", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!rename_to(h, L"mine\\closed", RENAME_REPLACE))
        wrong("replacing a closed file in a folder of ours: error %lu", GetLastError());

    CloseHandle(h);
    privilege(L"SeBackupPrivilege", true);

    if (opens(L"mine\\closed2", GENERIC_READ, 0))
        wrong("a closed file was opened without asking for a backup");

    if (!opens(L"mine\\closed2", GENERIC_READ, FILE_FLAG_BACKUP_SEMANTICS))
        wrong("a backup can't read a closed file: error %lu", GetLastError());

    if (opens(L"mine\\closed2", GENERIC_WRITE, FILE_FLAG_BACKUP_SEMANTICS))
        wrong("the right to back up let a file be written");

    privilege(L"SeBackupPrivilege", false);

    if (!DeleteFileW(in_dir(L"mine\\closed2")))
        wrong("deleting a closed file in a folder of ours: error %lu", GetLastError());

    make(L"twice", "twice");

    if (!opens(L"twice", GENERIC_READ, 0) || !says(L"twice", "twice"))
        wrong("a plain file");
}

/* whether the file h has open is called name now */
static bool called(HANDLE h, const wchar_t* name) {
    wchar_t path[1024];
    DWORD n = GetFinalPathNameByHandleW(h, path, 1024, VOLUME_NAME_NONE);
    size_t len = wcslen(name);

    return n && n < 1024 && n > len && path[n - len - 1] == L'\\' && !wcscmp(path + n - len, name);
}

/* a file renamed through one handle has its new name for all of them, also for deleting it */
static void renamed_through_another_handle(void) {
    FILE_DISPOSITION_INFO del = { TRUE };
    HANDLE before, h, after;

    make(L"old name", "renamed");

    before = open_as(L"old name", DELETE | GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    h = open_as(L"old name", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);
    after = open_as(L"old name", DELETE | GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    if (!rename_to(h, L"new name", 0))
        wrong("renaming a file with other handles: error %lu", GetLastError());

    if (!called(before, L"new name") || !called(h, L"new name") || !called(after, L"new name"))
        wrong("a handle has the old name: %d %d %d", called(before, L"new name"), called(h, L"new name"),
              called(after, L"new name"));

    if (!SetFileInformationByHandle(after, FileDispositionInfo, &del, sizeof(del)))
        wrong("deleting a renamed file through another handle: error %lu", GetLastError());

    CloseHandle(before);
    CloseHandle(h);
    CloseHandle(after);

    if (GetFileAttributesW(in_dir(L"new name")) != INVALID_FILE_ATTRIBUTES)
        wrong("a renamed file is still there after it was deleted through another handle");
}

/* Whoever asks for a reparse point's removal on something that isn't one is told so, and nothing is lost. */
static void not_a_reparse_point(void) {
    static const wchar_t* const names[] = { L"plain file", L"plain folder" };
    REPARSE_GUID_DATA_BUFFER none = { .ReparseTag = IO_REPARSE_TAG_SYMLINK };
    DWORD got;

    make(names[0], "contents");
    CreateDirectoryW(in_dir(names[1]), NULL);

    for (int i = 0; i < 2; i++) {
        HANDLE h = open_as(names[i], FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING,
                           FILE_FLAG_OPEN_REPARSE_POINT | FILE_FLAG_BACKUP_SEMANTICS);

        SetLastError(0);

        if (DeviceIoControl(h, FSCTL_DELETE_REPARSE_POINT, &none, REPARSE_HEADER, NULL, 0, &got, NULL) ||
            GetLastError() != ERROR_NOT_A_REPARSE_POINT)
            wrong("removing the reparse point of a %ls: error %lu", names[i], GetLastError());

        CloseHandle(h);
    }

    if (!says(names[0], "contents"))
        wrong("the plain file's contents are gone");
}

/* A WSL symlink whose data is too short for one: refused, or kept as it is (NTFS doesn't look into it) */
static void short_symlink(void) {
    REPARSE_GUID_DATA_BUFFER link = { .ReparseTag = 0xA000001D };
    LARGE_INTEGER size = { .QuadPart = 0 };
    DWORD got;

    for (WORD len = 0; len < 4; len++) {
        HANDLE h;

        make(L"short link", "x");

        h = open_as(L"short link", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING,
                    FILE_FLAG_OPEN_REPARSE_POINT);

        link.ReparseDataLength = len;

        DeviceIoControl(h, FSCTL_SET_REPARSE_POINT, &link, REPARSE_HEADER + len, NULL, 0, &got, NULL);
        CloseHandle(h);

        h = open_as(L"short link", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT);

        if (!GetFileSizeEx(h, &size) || size.QuadPart > 16)
            wrong("a symlink of %u bytes made a file of %lld bytes, error %lu", len, size.QuadPart, GetLastError());

        CloseHandle(h);
        DeleteFileW(in_dir(L"short link"));
    }
}

/* A reparse point set through a handle to a stream: refused, or it's the file's. The stream keeps its data either way. */
static void reparse_through_a_stream(void) {
    REPARSE_GUID_DATA_BUFFER link = { .ReparseTag = 0xA000001D, .ReparseDataLength = 10 };
    char got[16] = { 0 };
    DWORD n = 0;
    HANDLE h;
    BOOL set;

    make(L"has a stream", "contents");
    make(L"has a stream:s", "in a stream");
    memcpy(&link.ReparseGuid, "\2\0\0\0target", 10); /* (a tag of Microsoft's has no GUID: the data is there) */

    h = open_as(L"has a stream:s", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING,
                FILE_FLAG_OPEN_REPARSE_POINT);

    set = DeviceIoControl(h, FSCTL_SET_REPARSE_POINT, &link, REPARSE_HEADER + 10, NULL, 0, &n, NULL);

    CloseHandle(h);

    h = open_as(L"has a stream:s", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT);

    if (!ReadFile(h, got, sizeof(got), &n, NULL) || n != 11 || memcmp(got, "in a stream", 11))
        wrong("the stream has %lu bytes, '%.15s', after a reparse point was set through it (%d)", n, got, set);

    CloseHandle(h);

    if (set && !(GetFileAttributesW(in_dir(L"has a stream")) & FILE_ATTRIBUTE_REPARSE_POINT))
        wrong("a reparse point set through a stream isn't there");

    if (set) { /* (Btrfs gives a symlink of Linux as one of Windows) */
        BYTE through[2][512] = { 0 };

        for (int i = 0; i < 2; i++) {
            h = open_as(i ? L"has a stream:s" : L"has a stream", GENERIC_READ, SHARE_ALL, OPEN_EXISTING,
                        FILE_FLAG_OPEN_REPARSE_POINT);

            if (!DeviceIoControl(h, FSCTL_GET_REPARSE_POINT, NULL, 0, through[i], sizeof(through[i]), &n, NULL))
                wrong("reading it through the %s: error %lu", i ? "stream" : "file", GetLastError());

            CloseHandle(h);
        }

        if (memcmp(through[0], through[1], sizeof(through[0])))
            wrong("through the stream the file has another reparse point");
    }

    if (!set && !says(L"has a stream", "contents"))
        wrong("the file's contents are gone after a reparse point was refused");

    DeleteFileW(in_dir(L"has a stream"));
}

static NTSTATUS set_name(HANDLE h, ULONG class, const wchar_t* name) {
    rename_info ri = { 0 };
    IO_STATUS_BLOCK iosb;

    /* a stream's name goes as it is */
    if (name[0] != L':')
        wcscpy(ri.FileName, L"\\??\\");

    wcscat(ri.FileName, name[0] == L':' ? name : in_dir(name));

    ri.FileNameLength = (DWORD)(wcslen(ri.FileName) * sizeof(WCHAR));

    return NtSetInformationFile(h, &iosb, &ri, sizeof(ri), (FILE_INFORMATION_CLASS)class);
}

/* A folder moved into itself would have no path: whoever looks for its name would never end. */
static void folder_into_itself(void) {
    static const wchar_t* const to[] = { L"a folder\\x", L"a folder\\below", L"a folder\\below\\x", L"A FOLDER\\x" };
    HANDLE h;

    CreateDirectoryW(in_dir(L"a folder"), NULL);
    CreateDirectoryW(in_dir(L"a folder\\below"), NULL);

    for (int i = 0; i < 4; i++) {
        NTSTATUS st;

        h = open_as(L"a folder", DELETE, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
        st = set_name(h, NT_RENAME, to[i]);

        CloseHandle(h);

        if (NT_SUCCESS(st))
            wrong("a folder was moved to %ls", to[i]);
        else if (i == 0 && st != (NTSTATUS)0xc000000d /* STATUS_INVALID_PARAMETER */)
            wrong("moving a folder to %ls: %08lx", to[i], st);
    }

    if (!RemoveDirectoryW(in_dir(L"a folder\\below")) || !RemoveDirectoryW(in_dir(L"a folder")))
        wrong("the folder can't be deleted: error %lu", GetLastError());
}

/* Characters that can't be in names, for the programs that take a name for a pattern would do something else with it. */
static void forbidden_characters(void) {
    make(L"allowed", "x");

    for (const wchar_t* c = L"*?<>\"|\x01\x1f"; *c; c++) {
        wchar_t name[] = L"b.d", below[] = L"b.d\\x";
        NTSTATUS st;
        HANDLE h;

        name[1] = below[1] = *c;

        for (int i = 0; i < 2; i++) {
            h = CreateFileW(in_dir(i ? below : name), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, 0, NULL);

            if (h != INVALID_HANDLE_VALUE) {
                CloseHandle(h);
                wrong("a file with character %02x in its name was created", *c);
            } else if (GetLastError() != ERROR_INVALID_NAME)
                wrong("creating a file with character %02x in its path: error %lu", *c, GetLastError());
        }

        for (int i = 0; i < 2; i++) {
            h = open_as(L"allowed", DELETE | FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);
            st = set_name(h, i ? NT_LINK : NT_RENAME, name);

            CloseHandle(h);

            if (st != (NTSTATUS)0xc0000033 /* STATUS_OBJECT_NAME_INVALID */)
                wrong("%s a name with character %02x: %08lx", i ? "linking to" : "renaming to", *c, st);
        }
    }

    DeleteFileW(in_dir(L"allowed"));
}

/* A handle to a file that somebody else has deleted: nothing gives it a name again. */
static void deleted_file(void) {
    static const struct {
        const char* what;
        ULONG class;
        const wchar_t* name;
    } asked[] = {
        { "rename in its folder", NT_RENAME, L"came back" },
        { "rename to another folder", NT_RENAME, L"elsewhere\\came back" },
        { "link", NT_LINK, L"came back" },
    };

    uint64_t out[64];
    IO_STATUS_BLOCK iosb;

    CreateDirectoryW(in_dir(L"elsewhere"), NULL);

    for (int links = 1; links <= 2; links++) {
        for (size_t i = 0; i < sizeof(asked) / sizeof(asked[0]); i++) {
            NTSTATUS st;
            HANDLE h;

            make(L"deleted", "x");

            if (links == 2 && !CreateHardLinkW(in_dir(L"its other name"), in_dir(L"deleted"), NULL)) {
                DeleteFileW(in_dir(L"deleted"));

                break; /* there are no links here */
            }

            h = open_as(L"deleted", GENERIC_READ | GENERIC_WRITE | DELETE, SHARE_ALL, OPEN_EXISTING, 0);

            if (!DeleteFileW(in_dir(L"deleted")))
                wrong("deleting it: error %lu", GetLastError());

            /* (the answer may be anything) */
            NtQueryInformationFile(h, &iosb, out, sizeof(out), NT_LINKS);
            NtQueryInformationFile(h, &iosb, out, sizeof(out), NT_LINK_IDS);

            st = set_name(h, asked[i].class, asked[i].name);

            if (asked[i].class == NT_LINK && links == 2) { /* it's still a file, so it can have one more name */
                if (st < 0)
                    wrong("%s of a deleted file with another name: %08lx", asked[i].what, (unsigned long)st);
                else if (!says(asked[i].name, "x"))
                    wrong("the new name of a deleted file doesn't have its contents");
            } else if (st >= 0)
                wrong("%s of a deleted file with %d names worked", asked[i].what, links);

            CloseHandle(h);
            DeleteFileW(in_dir(asked[i].name));

            if (GetFileAttributesW(in_dir(L"deleted")) != INVALID_FILE_ATTRIBUTES)
                wrong("the file is still there after %s", asked[i].what);

            if (links == 2 && !says(L"its other name", "x"))
                wrong("its other name lost the file after %s", asked[i].what);

            DeleteFileW(in_dir(L"its other name"));
        }
    }
}

/* a second name doesn't change what the first is called */
static void names_of_links(void) {
    wchar_t name[MAX_PATH];
    int found = 0, seen = 0;
    DWORD n = MAX_PATH;
    HANDLE f;

    make(L"first name", "x");

    if (!CreateHardLinkW(in_dir(L"second name"), in_dir(L"first name"), NULL)) {
        wrong("making a link: error %lu", GetLastError());

        return;
    }

    f = FindFirstFileNameW(in_dir(L"first name"), 0, &n, name);

    if (f == INVALID_HANDLE_VALUE) {
        wrong("listing the names: error %lu", GetLastError());

        return;
    }

    do {
        const wchar_t* last = wcsrchr(name, L'\\');

        seen++;

        if (last && !wcscmp(last + 1, L"first name"))
            found |= 1;

        if (last && !wcscmp(last + 1, L"second name"))
            found |= 2;

        n = MAX_PATH;
    } while (FindNextFileNameW(f, &n, name));

    FindClose(f);

    if (seen != 2 || found != 3)
        wrong("of its two names %s%s%s listed (%d)", found & 1 ? "the first" : "", found == 3 ? " and " : "",
              found & 2 ? "the second" : "", seen);

    DeleteFileW(in_dir(L"second name"));
}

/* who may only read a file can't empty it by the way it's opened */
static void emptied_without_the_right(void) {
    static const DWORD how[] = { CREATE_ALWAYS, TRUNCATE_EXISTING };
    HANDLE h;

    privilege(L"SeBackupPrivilege", false);
    privilege(L"SeRestorePrivilege", false);
    create_with(L"readers", L"D:P(A;;0x1200af;;;WD)", 0, true);

    h = create_with(L"readers\\theirs", L"D:P(A;;FA;;;WD)", GENERIC_WRITE, false);

    put(h, 0, "theirs", 6);
    CloseHandle(h);

    {
        PSECURITY_DESCRIPTOR sd;

        ConvertStringSecurityDescriptorToSecurityDescriptorW(L"D:P(A;;FR;;;WD)", SDDL_REVISION_1, &sd, NULL);
        SetFileSecurityW(in_dir(L"readers\\theirs"), DACL_SECURITY_INFORMATION, sd);
        LocalFree(sd);
    }

    for (int i = 0; i < 2; i++) {
        /* (TRUNCATE_EXISTING wants GENERIC_WRITE of its callers) */
        h = CreateFileW(in_dir(L"readers\\theirs"), i ? GENERIC_WRITE : GENERIC_READ, SHARE_ALL, NULL, how[i], 0, NULL);

        if (h != INVALID_HANDLE_VALUE) {
            wrong("a file that may only be read was emptied (%d)", i);
            CloseHandle(h);
        } else if (GetLastError() != ERROR_ACCESS_DENIED)
            wrong("emptying it (%d): error %lu", i, GetLastError());

        if (!says(L"readers\\theirs", "theirs"))
            wrong("its contents are gone (%d)", i);
    }

    unlock(L"readers");
    unlock(L"readers\\theirs");
}

typedef struct {
    ULONG next;
    UCHAR flags, name_len;
    USHORT value_len;
    CHAR name[4];
} ea;

/* NTFS makes the names of attributes upper case (WinExt4 doesn't, as Linux tells them apart), but the caller's list stays
 * as it is: it may be in memory that can only be read. */
static void callers_eas(void) {
    ea* list = VirtualAlloc(NULL, 4096, MEM_COMMIT, PAGE_READWRITE);
    HANDLE h = open_as(L"callers", FILE_ALL_ACCESS, SHARE_ALL, CREATE_ALWAYS, 0);
    char got[64] = { 0 };
    IO_STATUS_BLOCK iosb;
    DWORD old;
    NTSTATUS st;

    list->name_len = 5;
    list->value_len = 1;

    memcpy(list->name, "lower\0v", 8);

    if (!VirtualProtect(list, 4096, PAGE_READONLY, &old))
        wrong("VirtualProtect: error %lu", GetLastError());

    st = NtSetEaFile(h, &iosb, list, offsetof(ea, name) + 7);

    if (st < 0)
        wrong("setting one from read-only memory: %08lx", (unsigned long)st);

    if (memcmp(list->name, "lower", 5))
        wrong("the caller's list was changed: %.5s", list->name);

    st = NtQueryEaFile(h, &iosb, got, sizeof(got), FALSE, NULL, 0, NULL, TRUE);

    if (st < 0 || _stricmp(((ea*)got)->name, "lower") || got[offsetof(ea, name) + 6] != 'v')
        wrong("read back: %08lx, %.5s", (unsigned long)st, ((ea*)got)->name);

    CloseHandle(h);
    DeleteFileW(in_dir(L"callers"));
    VirtualFree(list, 0, MEM_RELEASE);
}

/* Extended attributes that are too large are refused; the others are kept, and the volume goes on working. */
static void large_eas(void) {
    static const unsigned sizes[][2] = { { 1024, 0 }, { 4000, 0 }, { 15 * 1024, 0 }, { 17 * 1024, 0 }, { 40000, 0 },
                                         { 9000, 9000 }, { 40000, 40000 }, { 65000, 65000 }, { 65535, 0 } };

    char* buf = malloc(200000);
    char* got = malloc(200000);

    for (size_t i = 0; i < sizeof(sizes) / sizeof(sizes[0]); i++) {
        IO_STATUS_BLOCK iosb;
        NTSTATUS st;
        ULONG len = 0;
        HANDLE h = open_as(L"attributes", FILE_ALL_ACCESS, SHARE_ALL, CREATE_ALWAYS, 0);

        memset(buf, 0, 200000);

        for (int k = 0; k < 2 && sizes[i][k]; k++) {
            ea* e = (ea*)(buf + len);

            e->name_len = 2;
            e->value_len = (USHORT)sizes[i][k];
            e->name[0] = 'E';
            e->name[1] = (char)('A' + k);

            memset(&e->name[3], 'a' + k, sizes[i][k]);

            len += offsetof(ea, name) + 3 + sizes[i][k];

            if (!k && sizes[i][1]) {
                len = (len + 3) & ~3u;
                e->next = len;
            }
        }

        st = NtSetEaFile(h, &iosb, buf, len);

        if (!FlushFileBuffers(h))
            wrong("%u + %u bytes: flushing: error %lu", sizes[i][0], sizes[i][1], GetLastError());

        CloseHandle(h);

        h = open_as(L"attributes", FILE_ALL_ACCESS, SHARE_ALL, OPEN_EXISTING, 0);

        if (st >= 0) {
            memset(got, 0, 200000);

            st = NtQueryEaFile(h, &iosb, got, 200000, FALSE, NULL, 0, NULL, TRUE);

            if (st < 0 || iosb.Information != len || memcmp(got, buf, len))
                wrong("%u + %u bytes: read back otherwise: %08lx, %lu bytes", sizes[i][0], sizes[i][1],
                      (unsigned long)st, (unsigned long)iosb.Information);
        } else if (st != (NTSTATUS)0xC000004F && st != (NTSTATUS)0xC0000050 && st != (NTSTATUS)0x80000014)
            printf("EAs of %u + %u bytes: %08lx\n", sizes[i][0], sizes[i][1], (unsigned long)st);

        CloseHandle(h);
        make(L"after the attributes", "x");

        if (!DeleteFileW(in_dir(L"attributes")) || !DeleteFileW(in_dir(L"after the attributes")))
            wrong("%u + %u bytes: deleting: error %lu", sizes[i][0], sizes[i][1], GetLastError());
    }

    free(buf);
    free(got);
}

static bool id_of(const wchar_t* name, FILE_ID_INFO* id) {
    HANDLE h = open_as(name, FILE_READ_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    bool ok = GetFileInformationByHandleEx(h, FileIdInfo, id, sizeof(*id));

    CloseHandle(h);

    return ok;
}

static bool opens_by_id(const wchar_t* hint, const FILE_ID_INFO* id) {
    FILE_ID_DESCRIPTOR fid = { .dwSize = sizeof(fid), .Type = ExtendedFileIdType, .ExtendedFileId = id->FileId };
    HANDLE vol = open_as(hint, GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    HANDLE h = OpenFileById(vol, &fid, GENERIC_READ, SHARE_ALL, NULL, FILE_FLAG_BACKUP_SEMANTICS);
    DWORD error = GetLastError();

    CloseHandle(vol);

    if (h == INVALID_HANDLE_VALUE) {
        SetLastError(error);

        return false;
    }

    CloseHandle(h);

    return true;
}

/* a folder that has just been moved, and what's in it, are found by their IDs as before */
static void ids_after_a_move(void) {
    FILE_ID_INFO folder, file;

    CreateDirectoryW(in_dir(L"from"), NULL);
    CreateDirectoryW(in_dir(L"to"), NULL);
    CreateDirectoryW(in_dir(L"from\\moved"), NULL);
    make(L"from\\moved\\file", "x");

    if (!id_of(L"from\\moved", &folder) || !id_of(L"from\\moved\\file", &file) || !opens_by_id(L"to", &file)) {
        printf("no files by ID here: error %lu\n", GetLastError());

        return;
    }

    if (!MoveFileW(in_dir(L"from\\moved"), in_dir(L"to\\moved")))
        wrong("moving the folder: error %lu", GetLastError());

    if (!opens_by_id(L"to", &folder))
        wrong("the moved folder by its ID: error %lu", GetLastError());

    if (!opens_by_id(L"to", &file))
        wrong("a file in it by its ID: error %lu", GetLastError());

    if (!says(L"to\\moved\\file", "x"))
        wrong("the file isn't there");
}

/* a listing with IDs gives each file its own */
static void ids_in_a_listing(void) {
    static const wchar_t* const names[] = { L"one", L"two" };
    static uint64_t buf[2048];
    int seen = 0;
    HANDLE h;

    CreateDirectoryW(in_dir(L"listed"), NULL);
    make(L"listed\\one", "1");
    make(L"listed\\two", "2");

    h = open_as(L"listed", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);

    while (GetFileInformationByHandleEx(h, INFO_EXTD_DIRECTORY, buf, sizeof(buf))) {
        const char* p = (const char*)buf;

        for (;;) {
            const struct {
                ULONG next, index;
                LARGE_INTEGER times[4], end, alloc;
                ULONG atts, name_len, ea, tag;
                FILE_ID_128 id;
                WCHAR name[1];
            }* e = (const void*)p;

            for (int i = 0; i < 2; i++) {
                wchar_t path[32];
                FILE_ID_INFO id;

                if (e->name_len != wcslen(names[i]) * sizeof(WCHAR) || memcmp(e->name, names[i], e->name_len))
                    continue;

                seen++;

                _snwprintf(path, 32, L"listed\\%ls", names[i]);

                if (!id_of(path, &id) || memcmp(&id.FileId, &e->id, sizeof(e->id)))
                    wrong("%ls has another ID in the listing", names[i]);
            }

            if (!e->next)
                break;

            p += e->next;
        }
    }

    if (seen != 2)
        printf("no listing with IDs here: error %lu\n", GetLastError());

    CloseHandle(h);
}

/* how long a name is, and as much of it as fits, whatever the buffer's size */
static void length_of(const wchar_t* name) {
    HANDLE h = open_as(name, GENERIC_READ, SHARE_ALL, OPEN_ALWAYS, 0);
    static const ULONG large[] = { 0xfffe, 0x10000, 0x10002, 0x10010, 0x20000 };
    uint8_t *whole, *part;
    IO_STATUS_BLOCK io;
    NTSTATUS st;
    ULONG len;

    if (h == INVALID_HANDLE_VALUE)
        return;

    whole = calloc(1, 0x20000);
    part = malloc(0x20000);
    st = NtQueryInformationFile(h, &io, whole, 0x1000, (FILE_INFORMATION_CLASS)NT_NAME);
    len = *(ULONG*)whole;

    if (st || io.Information != 4 + len || len / sizeof(WCHAR) < wcslen(name) ||
        memcmp(whole + 4 + len - wcslen(name) * sizeof(WCHAR), name, wcslen(name) * sizeof(WCHAR)))
        wrong("the name: %08lx, %lu bytes", st, len);
    else {
        for (ULONG n = 8; n < 4 + len; n += 2) {
            memset(part, 0xee, 0x1000);

            st = NtQueryInformationFile(h, &io, part, n, (FILE_INFORMATION_CLASS)NT_NAME);

            if (st != (NTSTATUS)0x80000005 || *(ULONG*)part != len || memcmp(part + 4, whole + 4, n - 4) ||
                part[n] != 0xee)
                wrong("with %lu bytes of %lu: %08lx, a length of %lu", n, 4 + len, st, *(ULONG*)part);
        }

        for (int i = 0; i < 5; i++) {
            st = NtQueryInformationFile(h, &io, part, large[i], (FILE_INFORMATION_CLASS)NT_NAME);

            if (st || memcmp(part, whole, 4 + len))
                wrong("with %lx bytes: %08lx, a length of %lu", large[i], st, *(ULONG*)part);
        }
    }

    free(whole);
    free(part);
    CloseHandle(h);
}

static void length_of_a_name(void) {
    length_of(L"how long is this name");
}

static void length_of_a_streams_name(void) {
    length_of(L"how long:is the stream's");
    DeleteFileW(in_dir(L"how long:is the stream's")); /* (the harness doesn't compare streams) */
}

/* space allocated for a file says nothing about its size, and what's behind its small beginning stays zeros */
static void space_allocated(void) {
    static const ULONG allocated[] = { 100, 1 << 20 };
    static const char zeros[4096];

    for (int i = 0; i < 2; i++) {
        LARGE_INTEGER space = { .QuadPart = allocated[i] }, size = { 0 };
        UNICODE_STRING us;
        OBJECT_ATTRIBUTES oa;
        IO_STATUS_BLOCK iosb;
        wchar_t path[MAX_PATH + 8];
        NTSTATUS st;
        HANDLE h;

        swprintf(path, MAX_PATH + 8, L"\\??\\%ls", in_dir(L"allocated"));
        RtlInitUnicodeString(&us, path);
        InitializeObjectAttributes(&oa, &us, OBJ_CASE_INSENSITIVE, NULL, NULL);

        st = NtCreateFile(&h, GENERIC_READ | GENERIC_WRITE | SYNCHRONIZE, &oa, &iosb, &space, 0, SHARE_ALL, FILE_CREATE,
                          FILE_SYNCHRONOUS_IO_NONALERT | FILE_NON_DIRECTORY_FILE, NULL, 0);

        if (st < 0) {
            wrong("creating it with %lu bytes allocated: %08lx", allocated[i], (unsigned long)st);

            continue;
        }

        GetFileSizeEx(h, &size);

        if (size.QuadPart != 0)
            wrong("with %lu bytes allocated its size is %lld", allocated[i], size.QuadPart);

        put(h, 0, "beginning", 9);
        FlushFileBuffers(h);
        put(h, 900000, "end", 3);
        FlushFileBuffers(h);
        put(h, 3, "INN", 3);
        FlushFileBuffers(h);
        CloseHandle(h);

        h = open_as(L"allocated", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

        if (!holds(h, 0, "begINNing", 9) || !holds(h, 9, zeros, sizeof(zeros)) ||
            !holds(h, 900000 - 4096, zeros, sizeof(zeros)) || !holds(h, 900000, "end", 3))
            wrong("with %lu bytes allocated it has other contents", allocated[i]);

        size.QuadPart = 5;

        if (!SetFilePointerEx(h, size, NULL, FILE_BEGIN) || !SetEndOfFile(h))
            wrong("cutting it short: error %lu", GetLastError());

        CloseHandle(h);

        if (!says(L"allocated", "begIN"))
            wrong("with %lu bytes allocated and cut short it has other contents", allocated[i]);

        DeleteFileW(in_dir(L"allocated"));
    }
}

static void cut_to(HANDLE h, LONGLONG size) {
    LARGE_INTEGER to = { .QuadPart = size };

    if (!SetFilePointerEx(h, to, NULL, FILE_BEGIN) || !SetEndOfFile(h))
        wrong("setting the size to %lld: error %lu", size, GetLastError());
}

/* a small file that's on the disk, made longer, and cut to a size in between before that's there too */
static void cut_after_growing(void) {
    static const struct { DWORD small, longer, cut; } sizes[] = {
        { 1000, 3858, 2452 }, { 2000, 4096, 2049 }, { 100, 1500, 700 }, { 1500, 9000, 3000 }, { 3000, 6000, 5000 }
    };

    for (int i = 0; i < 5; i++) {
        LARGE_INTEGER size = { 0 };
        char data[9000];
        HANDLE h = open_as(L"cut", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

        for (int k = 0; k < 9000; k++)
            data[k] = (char)('A' + k % 53);

        put(h, 0, data, sizes[i].small + 50);
        cut_to(h, sizes[i].small);
        FlushFileBuffers(h);
        put(h, 0, data, sizes[i].longer);
        cut_to(h, sizes[i].cut);
        GetFileSizeEx(h, &size);

        if (size.QuadPart != sizes[i].cut)
            wrong("of %lu bytes, then %lu, cut to %lu: it has %lld", sizes[i].small, sizes[i].longer, sizes[i].cut,
                  size.QuadPart);
        else if (!holds(h, 0, data, sizes[i].cut))
            wrong("cut to %lu bytes it has other contents", sizes[i].cut);

        /* what was cut off doesn't come back */
        cut_to(h, 9000);
        memset(data + sizes[i].cut, 0, 9000 - sizes[i].cut);

        if (!holds(h, 0, data, 9000))
            wrong("cut to %lu bytes and made longer again it has other contents", sizes[i].cut);

        CloseHandle(h);
        DeleteFileW(in_dir(L"cut"));
    }
}

/* space allocated for a stream, as above for a file */
static void space_allocated_for_a_stream(void) {
    static const ULONG dispositions[] = { FILE_CREATE, FILE_OVERWRITE_IF };
    LARGE_INTEGER space = { .QuadPart = 100 }, size;
    FILE_ALLOCATION_INFO more = { .AllocationSize.QuadPart = 5000 };
    wchar_t path[MAX_PATH + 8];
    OBJECT_ATTRIBUTES oa;
    IO_STATUS_BLOCK iosb;
    UNICODE_STRING us;
    HANDLE h;

    make(L"has space", "contents");
    swprintf(path, MAX_PATH + 8, L"\\??\\%ls", in_dir(L"has space:stream"));
    RtlInitUnicodeString(&us, path);
    InitializeObjectAttributes(&oa, &us, OBJ_CASE_INSENSITIVE, NULL, NULL);

    for (int i = 0; i < 2; i++) {
        NTSTATUS st = NtCreateFile(&h, GENERIC_READ | GENERIC_WRITE | SYNCHRONIZE, &oa, &iosb, &space, 0, SHARE_ALL,
                                   dispositions[i], FILE_SYNCHRONOUS_IO_NONALERT | FILE_NON_DIRECTORY_FILE, NULL, 0);

        if (st < 0) {
            wrong("%s it with 100 bytes allocated: %08lx", i ? "overwriting" : "creating", (unsigned long)st);

            continue;
        }

        if (GetFileSizeEx(h, &size) && size.QuadPart != 0)
            wrong("%s with 100 bytes allocated its size is %lld", i ? "overwritten" : "created", size.QuadPart);

        put(h, 0, "beginning", 9);

        if (!SetFileInformationByHandle(h, FileAllocationInfo, &more, sizeof(more)))
            wrong("allocating 5000 bytes: error %lu", GetLastError());

        if (GetFileSizeEx(h, &size) && size.QuadPart != 9)
            wrong("with 5000 bytes allocated its size is %lld", size.QuadPart);

        CloseHandle(h);

        if (!says(L"has space:stream", "beginning"))
            wrong("it has other contents");
    }

    DeleteFileW(in_dir(L"has space"));
}

/* a file is there until its last handle is closed, whichever of its names that is by */
static void deleted_by_both_names(void) {
    HANDLE one, two;

    make(L"one name", "still here");

    if (!CreateHardLinkW(in_dir(L"two names"), in_dir(L"one name"), NULL)) {
        DeleteFileW(in_dir(L"one name"));

        return; /* there are no links here */
    }

    one = open_as(L"one name", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);
    two = open_as(L"two names", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!DeleteFileW(in_dir(L"one name")) || !DeleteFileW(in_dir(L"two names")))
        wrong("deleting both names: error %lu", GetLastError());

    CloseHandle(one);

    if (!holds(two, 0, "still here", 10))
        wrong("its data went with the handle by the other name");

    put(two, 100000, "more", 4);
    FlushFileBuffers(two);

    if (!holds(two, 100000, "more", 4))
        wrong("what was written after that isn't there");

    CloseHandle(two);
}

/* the right to add files to a folder is the one to write to a file */
static void size_of_a_folder(void) {
    static const ULONG classes[] = { 19, 20, 39 }; /* FileAllocation-, FileEndOfFile- and FileValidDataLengthInformation */
    LARGE_INTEGER size = { 0 };
    IO_STATUS_BLOCK iosb;
    DWORD n;
    HANDLE h;

    CreateDirectoryW(in_dir(L"sized"), NULL);
    make(L"sized\\inside", "x");

    h = open_as(L"sized", FILE_WRITE_DATA | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);

    for (int i = 0; i < 3; i++) {
        NTSTATUS st = NtSetInformationFile(h, &iosb, &size, sizeof(size), (FILE_INFORMATION_CLASS)classes[i]);

        if (st >= 0)
            wrong("class %lu set a folder's size", classes[i]);
    }

    if (WriteFile(h, "x", 1, &n, NULL))
        wrong("writing to a folder worked");

    CloseHandle(h);

    if (RemoveDirectoryW(in_dir(L"sized")))
        wrong("a folder with a file in it was deleted");

    if (!says(L"sized\\inside", "x"))
        wrong("the file in it isn't what it was");

    DeleteFileW(in_dir(L"sized\\inside"));
    RemoveDirectoryW(in_dir(L"sized"));
}

/* a stream that is deleted while it's open, and another one by its name */
static void stream_deleted_and_made_again(void) {
    HANDLE h, again, vol;
    wchar_t root[] = L"\\\\.\\X:";

    make(L"has one", "contents");
    make(L"has one:stream", "the first");

    h = open_as(L"has one:stream", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    if (!DeleteFileW(in_dir(L"has one:stream")))
        wrong("deleting it: error %lu", GetLastError());

    again = CreateFileW(in_dir(L"has one:stream"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_NEW, 0, NULL);

    if (again == INVALID_HANDLE_VALUE) { /* NTFS keeps the name until the stream is closed */
        if (GetLastError() != ERROR_ACCESS_DENIED && GetLastError() != ERROR_FILE_EXISTS)
            wrong("making it again: error %lu", GetLastError());

        CloseHandle(h);
        DeleteFileW(in_dir(L"has one"));

        return;
    }

    put(again, 0, "the second one", 14);
    CloseHandle(again);

    /* the driver forgets the new one, once it's on the disk and nobody has it open */
    root[4] = dir[0];
    vol = CreateFileW(root, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    for (int i = 0; i < 3; i++) {
        FlushFileBuffers(vol);
        Sleep(200);
    }

    CloseHandle(vol);

    if (!says(L"has one:stream", "the second one"))
        wrong("the new stream has other contents while the old one is open");

    if (!holds(h, 0, "the first", 9))
        wrong("the old one has other contents");

    CloseHandle(h);

    if (!says(L"has one:stream", "the second one"))
        wrong("the new stream has other contents after the old one was closed");

    DeleteFileW(in_dir(L"has one"));
}

/* the file is made for the stream: that it's read-only from then on doesn't keep the stream from being written */
static void read_only_from_the_start(void) {
    HANDLE h = CreateFileW(in_dir(L"born read-only:stream"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_NEW,
                           FILE_ATTRIBUTE_READONLY, NULL);

    if (h == INVALID_HANDLE_VALUE)
        wrong("creating it: error %lu", GetLastError());
    else {
        put(h, 0, "text", 4);
        CloseHandle(h);

        if (!says(L"born read-only:stream", "text"))
            wrong("the stream has other contents");

        if (!says(L"born read-only", ""))
            wrong("the file isn't empty");
    }

    SetFileAttributesW(in_dir(L"born read-only"), FILE_ATTRIBUTE_NORMAL);
    DeleteFileW(in_dir(L"born read-only"));
}

/* a folder's stream is data like a file's */
static void stream_of_a_folder(void) {
    UNICODE_STRING us;
    OBJECT_ATTRIBUTES oa;
    IO_STATUS_BLOCK iosb;
    HANDLE h, h2;
    NTSTATUS st;
    BYTE out[1024];

    CreateDirectoryW(in_dir(L"has a stream"), NULL);

    h = open_as(L"has a stream:stream", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    put(h, 0, "text", 4);

    if (!FlushFileBuffers(h))
        wrong("flushing it: error %lu", GetLastError());

    /* it isn't a folder: nothing is in it, or can be created there */
    RtlInitUnicodeString(&us, L"file");
    InitializeObjectAttributes(&oa, &us, OBJ_CASE_INSENSITIVE, h, NULL);

    st = NtCreateFile(&h2, GENERIC_WRITE | SYNCHRONIZE, &oa, &iosb, NULL, 0, SHARE_ALL, FILE_OPEN_IF,
                      FILE_SYNCHRONOUS_IO_NONALERT, NULL, 0);

    if (st >= 0) {
        wrong("a file was created in it");
        CloseHandle(h2);
    }

    if (GetFileInformationByHandleEx(h, FileIdBothDirectoryInfo, out, sizeof(out)))
        wrong("it could be listed");

    if (!holds(h, 0, "text", 4))
        wrong("it has other contents");

    CloseHandle(h);

    if (!says(L"has a stream:stream", "text"))
        wrong("it has other contents after it was closed");

    h = CreateFileW(in_dir(L"has a stream:stream"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        wrong("overwriting it: error %lu", GetLastError());
    else {
        put(h, 0, "new", 3);
        CloseHandle(h);

        if (!says(L"has a stream:stream", "new"))
            wrong("it has other contents after it was overwritten");
    }

    RemoveDirectoryW(in_dir(L"has a stream"));
}

/* Requests that have to wait, with a buffer that isn't there: whoever queues them has to find out. */
static void wild_pointers_that_wait(void) {
    char* gone = VirtualAlloc(NULL, 1 << 16, MEM_RESERVE | MEM_COMMIT, PAGE_READWRITE);
    char* block = VirtualAlloc(NULL, 1 << 16, MEM_RESERVE | MEM_COMMIT, PAGE_READWRITE);
    HANDLE event = CreateEventW(NULL, TRUE, FALSE, NULL), h;

    h = open_as(L"waited for", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    for (int i = 0; i < 16; i++)
        put(h, (uint64_t)i << 16, block, 1 << 16);

    CloseHandle(h);
    VirtualFree(gone, 0, MEM_RELEASE);

    for (int unbuffered = 0; unbuffered < 2; unbuffered++) {
        h = open_as(L"waited for", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING,
                    FILE_FLAG_OVERLAPPED | (unbuffered ? FILE_FLAG_NO_BUFFERING : 0));

        for (int i = 0; i < 64; i++) {
            OVERLAPPED o = { .Offset = (DWORD)(i / 4) << 16, .hEvent = event };
            BOOL ok = i & 1 ? WriteFile(h, gone, 1 << 16, NULL, &o) : ReadFile(h, gone, 1 << 16, NULL, &o);
            DWORD n;

            if (ok || (GetLastError() == ERROR_IO_PENDING && GetOverlappedResult(h, &o, &n, TRUE)))
                wrong("a %s with no buffer worked", i & 1 ? "write" : "read");
        }

        CloseHandle(h);
    }

    VirtualFree(block, 0, MEM_RELEASE);
    CloseHandle(event);
    DeleteFileW(in_dir(L"waited for"));
}

int wmain(int argc, wchar_t** argv) {
    static const struct {
        const char* name;
        const wchar_t* needs;
        void (*run)(void);
    } checks[] = {
        { "time of a write", L"clock", time_of_a_write },
        { "time after the cache", L"clock", time_after_the_cache },
        { "time given by another handle", NULL, time_given_by_another_handle },
        { "time given while the file is open", L"clock", time_given_while_open },
        { "time of a file open for long", L"clock", time_of_a_long_open_file },
        { "replacing an open file", L"posix", replace_an_open_file },
        { "deleting a read-only file", L"posix", delete_read_only },
        { "overwriting and hidden files", L"hidden", overwrite_hidden },
        { "attributes that aren't the caller's", NULL, attributes_of_others },
        { "zeroing a long range", L"sparse", zero_a_long_range },
        { "zeroing under a mapped view", L"sparse", zero_a_mapped_range },
        { "the ranges of a sparse file", L"sparse", ranges_of_a_sparse_file },
        { "wild pointers", NULL, wild_pointers },
        { "a copy of a file being written", NULL, copy_of_a_file_being_written },
        { "emptying an open file", NULL, emptied_while_open },
        { "the volume of a folder", NULL, volume_of_a_folder },
        { "the streams of a file", L"streams", streams_of_a_file },
        { "stream names", L"streams", stream_names },
        { "the ACL of a new file", L"acl", acl_of_a_new_file },
        { "replacing without the right", L"acl", replace_without_the_right },
        { "rights that aren't the file's", L"acl", rights_from_elsewhere },
        { "a file renamed through another handle", NULL, renamed_through_another_handle },
        { "removing no reparse point", L"posix", not_a_reparse_point },
        { "a symlink that is too short", L"posix", short_symlink },
        { "a reparse point through a stream", L"streams", reparse_through_a_stream },
        { "zeroing past the end", L"sparse", zero_past_the_end },
        { "a handle to a deleted file", L"posix", deleted_file },
        { "a folder moved into itself", NULL, folder_into_itself },
        { "characters that can't be in names", NULL, forbidden_characters },
        { "the names of links", L"linknames", names_of_links },
        { "emptying without the right", L"acl", emptied_without_the_right },
        { "large extended attributes", NULL, large_eas },
        { "IDs after a move", L"posix", ids_after_a_move },
        { "IDs in a listing", L"posix", ids_in_a_listing },
        { "the time after a stream was written", L"streams", time_after_a_stream },
        { "the caller's list of attributes", L"posix", callers_eas },
        { "the length of a name", NULL, length_of_a_name },
        { "the length of a stream's name", L"streams", length_of_a_streams_name },
        { "space allocated for a file", NULL, space_allocated },
        { "cut after growing", NULL, cut_after_growing },
        { "space allocated for a stream", L"streams", space_allocated_for_a_stream },
        { "a file deleted by both its names", L"posix", deleted_by_both_names },
        { "the size of a folder", NULL, size_of_a_folder },
        { "a file that's read-only from the start", L"streams", read_only_from_the_start },
        { "a stream of a folder", L"streams", stream_of_a_folder },
        { "a stream deleted and made again", L"streams", stream_deleted_and_made_again },
        { "wild pointers of requests that wait", NULL, wild_pointers_that_wait },
        { "times by the clock", L"clock", times_by_the_clock },
    };

    setvbuf(stdout, NULL, _IONBF, 0);

    if (argc < 2) {
        printf("usage: habits <directory> [acl] [streams] [sparse] [posix] [hidden] [clock] [linknames] [@first-last]\n");

        return 2;
    }

    dir = argv[1];

    for (size_t i = 0; i < sizeof(checks) / sizeof(checks[0]); i++) {
        bool has = !checks[i].needs, chosen = true;
        unsigned first, last;

        for (int a = 2; a < argc; a++)
            if (swscanf(argv[a], L"@%u-%u", &first, &last) == 2)
                chosen = i >= first && i <= last;
            else
                has |= checks[i].needs && !wcscmp(argv[a], checks[i].needs);

        if (!has || !chosen)
            continue;

        check = checks[i].name;
        bad = false;

        checks[i].run();

        if (bad)
            printf("\n");
        else
            printf("OK %s\n", check);
    }

    printf("HABITS_DONE\n");

    return 0;
}
