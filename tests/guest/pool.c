/* SPDX-License-Identifier: LGPL-2.1-or-later
 * Copyright (C) 2026 Dénes Tornyi */

/* Whether requests leave memory of the kernel behind, for test F44.
 *
 *   pool <directory> <times> [word]     (word: only the checks that have it in their name)
 *
 * Makes each kind of request that many times, those that fail, too, and compares how many allocations of each pool tag
 * there are before and after. What a file system keeps for a while (a cache) doesn't grow with each request;
 * what grows by about one a request, three times in a row, is a leak.
 *
 * Prints "LEAK <request>: <tag> <how many> in <times>, <bytes> bytes" and POOL_DONE at the end.
 */

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winioctl.h>
#include <winternl.h>
#include <aclapi.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <wchar.h>

#define ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)
#define POOL_TAG_INFORMATION 22
#define REPARSE_HEADER 8
#define INFO_DISPOSITION_EX 21
#define INFO_RENAME_EX 22

NTSTATUS NTAPI NtSetEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG);
NTSTATUS NTAPI NtQueryEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, BOOLEAN, PVOID, ULONG, PULONG, BOOLEAN);
NTSTATUS NTAPI NtQueryDirectoryFile(HANDLE, HANDLE, PIO_APC_ROUTINE, PVOID, PIO_STATUS_BLOCK, PVOID, ULONG, ULONG,
                                    BOOLEAN, PUNICODE_STRING, BOOLEAN);

typedef struct {
    char tag[4];
    ULONG paged_allocs, paged_frees;
    SIZE_T paged_used;
    ULONG nonpaged_allocs, nonpaged_frees;
    SIZE_T nonpaged_used;
} pool_tag;

typedef struct {
    ULONG count;
    pool_tag tags[1];
} pool_tags;

static wchar_t dir[MAX_PATH], volume[8];
static char buf[65536];

static const wchar_t* at(const wchar_t* name) {
    static wchar_t names[4][MAX_PATH];
    static int n;
    wchar_t* p = names[n++ % 4];

    _snwprintf(p, MAX_PATH, L"%ls\\%ls", dir, name);

    p[MAX_PATH - 1] = 0;

    return p;
}

static HANDLE file(const wchar_t* name, DWORD access, DWORD share, DWORD disposition, DWORD flags) {
    return CreateFileW(at(name), access, share, NULL, disposition, flags, NULL);
}

static HANDLE rw(const wchar_t* name) {
    return file(name, GENERIC_READ | GENERIC_WRITE | DELETE, ALL, OPEN_ALWAYS, 0);
}

static void done(HANDLE h) {
    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);
}

/* ---- the requests; i is the how manieth ---- */

static void open_close(int i) {
    done(rw(L"a"));
}

/* (each try to open something on a volume that can't be mounted has Windows try to mount it again: test B30) */
static void open_root(int i) {
    wchar_t root[8];

    _snwprintf(root, 8, L"%lc:\\", dir[0]);
    done(CreateFileW(root, GENERIC_READ, ALL, NULL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, NULL));
}

static void open_missing(int i) {
    done(file(L"missing", GENERIC_READ, ALL, OPEN_EXISTING, 0));
}

static void open_missing_folder(int i) {
    done(file(L"missing\\x", GENERIC_READ, ALL, OPEN_EXISTING, 0));
}

static void open_below_file(int i) {
    done(file(L"a\\x", GENERIC_READ, ALL, OPEN_EXISTING, 0));
}

static void open_bad_name(int i) {
    done(file(L"b*d?", GENERIC_WRITE, ALL, CREATE_ALWAYS, 0));
}

static void open_long_name(int i) {
    wchar_t n[262] = { 0 };

    wmemset(n, L'x', 256);
    done(CreateFileW(at(n), GENERIC_WRITE, ALL, NULL, CREATE_ALWAYS, 0, NULL));
}

static void create_existing(int i) {
    done(file(L"a", GENERIC_WRITE, ALL, CREATE_NEW, 0));
}

static void create_folder_existing(int i) {
    CreateDirectoryW(at(L"folder"), NULL);
}

static void open_folder_as_file(int i) {
    done(file(L"folder", GENERIC_READ, ALL, OPEN_EXISTING, 0));
}

static void open_hidden_wrongly(int i) {
    done(file(L"hidden", GENERIC_WRITE, ALL, CREATE_ALWAYS, 0));
}

static void open_readonly(int i) {
    done(file(L"readonly", GENERIC_WRITE, ALL, OPEN_EXISTING, 0));
}

static void sharing_violation(int i) {
    HANDLE h = file(L"a", GENERIC_READ, 0, OPEN_EXISTING, 0);

    done(file(L"a", GENERIC_READ, ALL, OPEN_EXISTING, 0));
    done(h);
}

static void overwrite(int i) {
    done(file(L"over", GENERIC_WRITE, ALL, CREATE_ALWAYS, 0));
}

static void create_delete(int i) {
    done(file(L"new", GENERIC_WRITE, ALL, CREATE_ALWAYS, 0));
    DeleteFileW(at(L"new"));
}

static void delete_on_close(int i) {
    done(file(L"new", GENERIC_WRITE | DELETE, ALL, CREATE_ALWAYS, FILE_FLAG_DELETE_ON_CLOSE));
}

static void folder(int i) {
    CreateDirectoryW(at(L"new folder"), NULL);
    RemoveDirectoryW(at(L"new folder"));
}

static void delete_full_folder(int i) {
    RemoveDirectoryW(at(L"folder"));
}

static void small_write(int i) {
    HANDLE h = rw(L"small");
    DWORD n;

    WriteFile(h, buf, 100 + i % 50, &n, NULL);
    done(h);
}

static void large_write(int i) {
    HANDLE h = rw(L"large");
    DWORD n;

    WriteFile(h, buf, sizeof(buf), &n, NULL);
    done(h);
}

static void flushed_write(int i) {
    HANDLE h = rw(L"flushed");
    DWORD n;

    WriteFile(h, buf, 5000, &n, NULL);
    FlushFileBuffers(h);
    done(h);
}

static void unbuffered(int i) {
    static _Alignas(4096) char b[8192];
    HANDLE h = file(L"unbuffered", GENERIC_READ | GENERIC_WRITE, ALL, OPEN_ALWAYS,
                    FILE_FLAG_NO_BUFFERING | FILE_FLAG_WRITE_THROUGH);

    DWORD n;

    WriteFile(h, b, sizeof(b), &n, NULL);
    SetFilePointer(h, 0, NULL, FILE_BEGIN);
    ReadFile(h, b, sizeof(b), &n, NULL);
    ReadFile(h, b, sizeof(b), &n, NULL); /* past the end */
    done(h);
}

static void read_small(int i) {
    HANDLE h = rw(L"a");
    char b[64];
    DWORD n;

    ReadFile(h, b, sizeof(b), &n, NULL);
    done(h);
}

static void overlapped(int i) {
    HANDLE h = file(L"large", GENERIC_READ, ALL, OPEN_EXISTING, FILE_FLAG_OVERLAPPED), e = CreateEventW(NULL, TRUE,
                                                                                                        FALSE, NULL);

    OVERLAPPED ov = { .hEvent = e };
    DWORD n;

    if (!ReadFile(h, buf, 4096, NULL, &ov) && GetLastError() == ERROR_IO_PENDING)
        GetOverlappedResult(h, &ov, &n, TRUE);

    CloseHandle(e);
    done(h);
}

static void resize(int i) {
    HANDLE h = rw(L"sized");

    SetFilePointer(h, (i % 3) * 70000, NULL, FILE_BEGIN);
    SetEndOfFile(h);
    done(h);
}

static void allocate(int i) {
    HANDLE h = rw(L"allocated");
    FILE_ALLOCATION_INFO a = { .AllocationSize.QuadPart = (i % 3) * 100000 };

    SetFileInformationByHandle(h, FileAllocationInfo, &a, sizeof(a));
    done(h);
}

static void map(int i) {
    HANDLE h = rw(L"mapped"), m = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 65536, NULL);
    char* p = m ? MapViewOfFile(m, FILE_MAP_WRITE, 0, 0, 0) : NULL;

    if (p) {
        p[i % 65536] = (char)i;

        UnmapViewOfFile(p);
    }

    if (m)
        CloseHandle(m);

    done(h);
}

static void rename_there_and_back(int i) {
    MoveFileW(at(L"small"), at(L"moved"));
    MoveFileW(at(L"moved"), at(L"small"));
}

static void rename_across(int i) {
    MoveFileW(at(L"small"), at(L"folder\\moved"));
    MoveFileW(at(L"folder\\moved"), at(L"small"));
}

static void rename_folder(int i) {
    MoveFileW(at(L"folder"), at(L"folder2"));
    MoveFileW(at(L"folder2"), at(L"folder"));
}

static void rename_onto(int i) {
    MoveFileW(at(L"small"), at(L"a"));
}

static void rename_below_itself(int i) {
    MoveFileW(at(L"folder"), at(L"folder\\x"));
}

static void rename_replacing(int i) {
    done(rw(L"source"));
    MoveFileExW(at(L"source"), at(L"over"), MOVEFILE_REPLACE_EXISTING);
}

static void replace_file(int i) {
    done(rw(L"source"));
    ReplaceFileW(at(L"over"), at(L"source"), at(L"backup"), 0, NULL, NULL);
}

static void posix_rename(int i) {
    HANDLE h = rw(L"source"), t = rw(L"over");
    struct {
        DWORD Flags;
        HANDLE Root;
        DWORD Length;
        WCHAR Name[MAX_PATH];
    } r = { .Flags = 3 };

    wcscpy(r.Name, at(L"over"));

    r.Length = (DWORD)(wcslen(r.Name) * 2);

    SetFileInformationByHandle(h, (FILE_INFO_BY_HANDLE_CLASS)INFO_RENAME_EX, &r, sizeof(r));
    done(t);
    done(h);
}

static void posix_delete(int i) {
    HANDLE h = rw(L"gone"), h2 = rw(L"gone");
    DWORD flags = 3;

    SetFileInformationByHandle(h, (FILE_INFO_BY_HANDLE_CLASS)INFO_DISPOSITION_EX, &flags, sizeof(flags));
    done(h);
    done(h2);
}

static void link_unlink(int i) {
    CreateHardLinkW(at(L"another name"), at(L"a"), NULL);
    DeleteFileW(at(L"another name"));
}

static void link_existing(int i) {
    CreateHardLinkW(at(L"small"), at(L"a"), NULL);
}

static void link_names(int i) {
    wchar_t n[MAX_PATH];
    DWORD len = MAX_PATH;
    HANDLE f = FindFirstFileNameW(at(L"a"), 0, &len, n);

    if (f != INVALID_HANDLE_VALUE)
        FindClose(f);
}

static void stream(int i) {
    HANDLE h = rw(L"a:stream");
    DWORD n;

    WriteFile(h, buf, 50, &n, NULL);
    done(h);
}

static void stream_delete(int i) {
    done(rw(L"a:gone"));
    DeleteFileW(at(L"a:gone"));
}

static void stream_missing(int i) {
    done(file(L"a:missing", GENERIC_READ, ALL, OPEN_EXISTING, 0));
}

static void streams(int i) {
    WIN32_FIND_STREAM_DATA d;
    HANDLE f = FindFirstStreamW(at(L"a"), FindStreamInfoStandard, &d, 0);

    if (f != INVALID_HANDLE_VALUE) {
        while (FindNextStreamW(f, &d))
            ;

        FindClose(f);
    }
}

static void list(const wchar_t* pattern) {
    WIN32_FIND_DATAW d;
    HANDLE f = FindFirstFileW(at(pattern), &d);

    if (f != INVALID_HANDLE_VALUE) {
        while (FindNextFileW(f, &d))
            ;

        FindClose(f);
    }
}

static void list_all(int i) {
    list(L"*");
}

static void list_some(int i) {
    list(L"s*l?");
}

static void list_none(int i) {
    list(L"no such*");
}

static void list_classes(int i) {
    static const ULONG classes[] = { 1, 2, 3, 12, 37, 38, 60, 63, 99 };
    HANDLE h = file(L"", GENERIC_READ, ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    IO_STATUS_BLOCK io;

    for (size_t k = 0; k < sizeof(classes) / sizeof(*classes); k++)
        NtQueryDirectoryFile(h, NULL, NULL, NULL, &io, buf, k % 2 ? 4096 : 100, classes[k], FALSE, NULL, TRUE);

    done(h);
}

static void query_all(int i) {
    HANDLE h = rw(L"a");
    IO_STATUS_BLOCK io;

    for (ULONG c = 1; c < 80; c++)
        NtQueryInformationFile(h, &io, buf, c % 2 ? 4096 : 24, (FILE_INFORMATION_CLASS)c);

    done(h);
}

static void query_folder(int i) {
    HANDLE h = file(L"folder", GENERIC_READ, ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    IO_STATUS_BLOCK io;

    for (ULONG c = 1; c < 80; c++)
        NtQueryInformationFile(h, &io, buf, 4096, (FILE_INFORMATION_CLASS)c);

    done(h);
}

static void query_volume(int i) {
    HANDLE h = rw(L"a");
    IO_STATUS_BLOCK io;

    for (ULONG c = 1; c < 16; c++)
        NtQueryVolumeInformationFile(h, &io, buf, 512, (FS_INFORMATION_CLASS)c);

    done(h);
}

static void set_wrongly(int i) { /* what's refused, as the buffer is too small */
    HANDLE h = rw(L"a");
    IO_STATUS_BLOCK io;

    memset(buf, 0, 16);

    for (ULONG c = 1; c < 80; c++)
        if (c != 13 && c != 64) /* (not deleted) */
            NtSetInformationFile(h, &io, buf, 2, (FILE_INFORMATION_CLASS)c);

    done(h);
}

static void times(int i) {
    HANDLE h = rw(L"a");
    FILE_BASIC_INFO b;

    GetFileInformationByHandleEx(h, FileBasicInfo, &b, sizeof(b));

    b.LastWriteTime.QuadPart += 10000000;

    SetFileInformationByHandle(h, FileBasicInfo, &b, sizeof(b));
    done(h);
}

static void attributes(int i) {
    SetFileAttributesW(at(L"small"), i % 2 ? FILE_ATTRIBUTE_HIDDEN : FILE_ATTRIBUTE_NORMAL);
}

static void security(int i) {
    PSECURITY_DESCRIPTOR sd = NULL;
    PACL dacl = NULL;

    if (!GetNamedSecurityInfoW((LPWSTR)at(L"small"), SE_FILE_OBJECT, DACL_SECURITY_INFORMATION, NULL, NULL, &dacl, NULL,
                               &sd))
        SetNamedSecurityInfoW((LPWSTR)at(L"small"), SE_FILE_OBJECT,
                              DACL_SECURITY_INFORMATION |
                              (i % 2 ? PROTECTED_DACL_SECURITY_INFORMATION : UNPROTECTED_DACL_SECURITY_INFORMATION),
                              NULL, NULL, dacl, NULL);

    LocalFree(sd);
}

static void eas(int i) {
    struct {
        ULONG next;
        UCHAR flags, name_len;
        USHORT value_len;
        char data[32];
    } ea = { 0, 0, 4, 5, "NAME\0value" };

    HANDLE h = rw(L"a");
    IO_STATUS_BLOCK io;

    ea.value_len = i % 2 ? 5 : 0; /* (0: removes it) */

    NtSetEaFile(h, &io, &ea, sizeof(ea));
    NtQueryEaFile(h, &io, buf, 4096, FALSE, NULL, 0, NULL, TRUE);
    NtQueryEaFile(h, &io, buf, 8, FALSE, NULL, 0, NULL, TRUE);
    done(h);
}

static void by_id(int i) {
    HANDLE v = CreateFileW(dir, 0, ALL, NULL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, NULL), h = rw(L"a");
    BY_HANDLE_FILE_INFORMATION b;
    FILE_ID_DESCRIPTOR id = { .dwSize = sizeof(id), .Type = FileIdType };

    if (GetFileInformationByHandle(h, &b)) {
        id.FileId.LowPart = b.nFileIndexLow;
        id.FileId.HighPart = (LONG)b.nFileIndexHigh;

        done(OpenFileById(v, &id, GENERIC_READ, ALL, NULL, 0));

        id.FileId.LowPart += 100000; /* there's none */

        done(OpenFileById(v, &id, GENERIC_READ, ALL, NULL, 0));
    }

    done(h);
    done(v);
}

static void reparse(int i) {
    REPARSE_GUID_DATA_BUFFER r = { .ReparseTag = 0x80000023, .ReparseDataLength = 0 }; /* a socket */
    HANDLE h = file(L"reparse", GENERIC_READ | GENERIC_WRITE, ALL, OPEN_ALWAYS, FILE_FLAG_OPEN_REPARSE_POINT);
    DWORD n;

    DeviceIoControl(h, FSCTL_SET_REPARSE_POINT, &r, REPARSE_HEADER, NULL, 0, &n, NULL);
    DeviceIoControl(h, FSCTL_GET_REPARSE_POINT, NULL, 0, buf, 4096, &n, NULL);

    r.ReparseTag++;

    DeviceIoControl(h, FSCTL_DELETE_REPARSE_POINT, &r, REPARSE_HEADER, NULL, 0, &n, NULL); /* another one's */

    r.ReparseTag--;

    DeviceIoControl(h, FSCTL_DELETE_REPARSE_POINT, &r, REPARSE_HEADER, NULL, 0, &n, NULL);
    done(h);
}

static void symlink(int i) {
    CreateSymbolicLinkW(at(L"link"), L"a", 0);
    done(file(L"link", GENERIC_READ, ALL, OPEN_EXISTING, 0));
    DeleteFileW(at(L"link"));
}

static void through_link(int i) {
    done(file(L"to folder\\in folder", GENERIC_READ, ALL, OPEN_EXISTING, 0));
}

static void byte_locks(int i) {
    HANDLE h = rw(L"a"), h2 = rw(L"a");
    DWORD n;

    LockFile(h, 0, 0, 10, 0);
    LockFile(h2, 5, 0, 10, 0); /* refused */
    WriteFile(h2, buf, 5, &n, NULL); /* refused */
    LockFile(h, 100, 0, 10, 0);
    UnlockFile(h, 0, 0, 10, 0);
    done(h2);
    done(h); /* with a lock left */
}

static void oplock(int i) {
    static const DWORD kinds[] = { FSCTL_REQUEST_BATCH_OPLOCK, FSCTL_REQUEST_OPLOCK_LEVEL_1,
                                   FSCTL_REQUEST_OPLOCK_LEVEL_2, FSCTL_REQUEST_FILTER_OPLOCK };

    HANDLE h = file(L"oplock", GENERIC_READ, ALL, OPEN_ALWAYS, FILE_FLAG_OVERLAPPED), e = CreateEventW(NULL, TRUE,
                                                                                                       FALSE, NULL);

    OVERLAPPED ov = { .hEvent = e };
    DWORD n;

    if (!DeviceIoControl(h, kinds[i % 4], NULL, 0, NULL, 0, NULL, &ov) && GetLastError() == ERROR_IO_PENDING) {
        if (i % 3 == 0)
            CancelIo(h);

        done(h);
        GetOverlappedResult(h, &ov, &n, FALSE);
        WaitForSingleObject(e, 5000);
    } else
        done(h);

    CloseHandle(e);
}

static void notify(int i) {
    HANDLE h = file(L"folder", GENERIC_READ, ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OVERLAPPED);
    HANDLE e = CreateEventW(NULL, TRUE, FALSE, NULL);
    OVERLAPPED ov = { .hEvent = e };
    static DWORD b[1024];

    if (ReadDirectoryChangesW(h, b, sizeof(b), i % 2, FILE_NOTIFY_CHANGE_FILE_NAME, NULL, &ov, NULL)) {
        if (i % 3 == 0)
            CancelIo(h);
        else if (i % 3 == 1) {
            done(rw(L"folder\\noted"));
            DeleteFileW(at(L"folder\\noted"));
        }
    }

    done(h);
    WaitForSingleObject(e, 5000);
    CloseHandle(e);
}

static void controls(int i) { /* every control code of file systems without what it needs */
    HANDLE h = rw(L"a");
    DWORD n;

    for (DWORD f = 0; f < 256; f++) {
        DWORD code = CTL_CODE(FILE_DEVICE_FILE_SYSTEM, f, METHOD_BUFFERED, FILE_ANY_ACCESS);

        if (f <= 8 || f == 21 || f == 144) /* oplocks (they would wait), and what's for volumes */
            continue;

        DeviceIoControl(h, code, NULL, 0, NULL, 0, &n, NULL);
    }

    done(h);
}

static void sparse(int i) {
    HANDLE h = rw(L"sparse");
    FILE_ZERO_DATA_INFORMATION z = { .FileOffset.QuadPart = 0, .BeyondFinalZero.QuadPart = 65536 };
    FILE_ALLOCATED_RANGE_BUFFER q = { .Length.QuadPart = 1 << 20 }, r[8];
    STARTING_VCN_INPUT_BUFFER s = { 0 };
    DWORD n;

    DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &n, NULL);
    WriteFile(h, buf, sizeof(buf), &n, NULL);
    DeviceIoControl(h, FSCTL_SET_ZERO_DATA, &z, sizeof(z), NULL, 0, &n, NULL);
    DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, &q, sizeof(q), r, sizeof(r), &n, NULL);
    DeviceIoControl(h, FSCTL_GET_RETRIEVAL_POINTERS, &s, sizeof(s), buf, 4096, &n, NULL);
    done(h);
}

static void object_id(int i) {
    HANDLE h = rw(L"a");
    DWORD n;

    DeviceIoControl(h, FSCTL_CREATE_OR_GET_OBJECT_ID, NULL, 0, buf, sizeof(FILE_OBJECTID_BUFFER), &n, NULL);
    done(h);
}

static void compression(int i) {
    HANDLE h = rw(L"compressed");
    USHORT c = i % 2 ? COMPRESSION_FORMAT_DEFAULT : COMPRESSION_FORMAT_NONE;
    DWORD n;

    DeviceIoControl(h, FSCTL_SET_COMPRESSION, &c, sizeof(c), NULL, 0, &n, NULL);
    memset(buf, 'c', 20000);
    WriteFile(h, buf, 20000, &n, NULL);
    FlushFileBuffers(h);
    done(h);
}

static void clone(int i) {
    HANDLE s = rw(L"large"), h = rw(L"clone");
    DUPLICATE_EXTENTS_DATA d = { .FileHandle = s, .ByteCount.QuadPart = 65536 };
    DWORD n;

    SetFilePointer(h, 65536, NULL, FILE_BEGIN);
    SetEndOfFile(h);
    DeviceIoControl(h, FSCTL_DUPLICATE_EXTENTS_TO_FILE, &d, sizeof(d), NULL, 0, &n, NULL);
    done(h);
    done(s);
}

static void volume_handle(int i) {
    HANDLE v = CreateFileW(volume, GENERIC_READ, ALL, NULL, OPEN_EXISTING, 0, NULL);
    DWORD n;

    ReadFile(v, buf, 4096, &n, NULL);
    DeviceIoControl(v, FSCTL_IS_VOLUME_MOUNTED, NULL, 0, NULL, 0, &n, NULL);
    DeviceIoControl(v, FSCTL_LOCK_VOLUME, NULL, 0, NULL, 0, &n, NULL); /* refused: our directory is open */
    DeviceIoControl(v, IOCTL_DISK_GET_LENGTH_INFO, NULL, 0, buf, 64, &n, NULL);
    DeviceIoControl(v, 0x2d1400, buf, 12, buf + 64, 1024, &n, NULL);
    done(v);
}

static void flush_volume(int i) {
    HANDLE v = CreateFileW(volume, GENERIC_READ | GENERIC_WRITE, ALL, NULL, OPEN_EXISTING, 0, NULL);

    if (i % 10 == 0) { /* (slow) */
        done(rw(i % 20 ? L"flushed 1" : L"flushed 2"));
        FlushFileBuffers(v);
    }

    done(v);
}

static const struct {
    const char* name;
    void (*run)(int);
} requests[] = {
#define R(f) { #f, f }
    R(open_close), R(open_root), R(open_missing), R(open_missing_folder), R(open_below_file), R(open_bad_name), R(open_long_name),
    R(create_existing), R(create_folder_existing), R(open_folder_as_file), R(open_hidden_wrongly), R(open_readonly), R(sharing_violation), R(overwrite),
    R(create_delete), R(delete_on_close), R(folder), R(delete_full_folder), R(small_write), R(large_write), R(flushed_write), R(unbuffered),
    R(read_small), R(overlapped), R(resize), R(allocate), R(map), R(rename_there_and_back), R(rename_across), R(rename_folder),
    R(rename_onto), R(rename_below_itself), R(rename_replacing), R(replace_file), R(posix_rename), R(posix_delete), R(link_unlink),
    R(link_existing), R(link_names), R(stream), R(stream_delete), R(stream_missing), R(streams), R(list_all), R(list_some), R(list_none),
    R(list_classes), R(query_all), R(query_folder), R(query_volume), R(set_wrongly), R(times), R(attributes), R(security), R(eas), R(by_id),
    R(reparse), R(symlink), R(through_link), R(byte_locks), R(oplock), R(notify), R(controls), R(sparse), R(object_id), R(compression),
    R(clone), R(volume_handle), R(flush_volume),
#undef R
};

/* ---- counting ---- */

static pool_tags* snapshot(void) {
    ULONG size = 1 << 20, got;
    pool_tags* t = malloc(size);

    while (NtQuerySystemInformation((SYSTEM_INFORMATION_CLASS)POOL_TAG_INFORMATION, t, size,
                                    &got) == (NTSTATUS)0xc0000004) {
        size *= 2;
        t = realloc(t, size);
    }

    return t;
}

static LONG alive(const pool_tag* t) {
    return (LONG)(t->paged_allocs - t->paged_frees + t->nonpaged_allocs - t->nonpaged_frees);
}

static const pool_tag* find(const pool_tags* t, const char* tag) {
    for (ULONG i = 0; i < t->count; i++)
        if (!memcmp(t->tags[i].tag, tag, 4))
            return &t->tags[i];

    return NULL;
}

/* the tag that has grown the most, by at least the limit (NULL: none) */
static const pool_tag* grown(const pool_tags* before, const pool_tags* after, const char* only, LONG limit, LONG* by,
                             SSIZE_T* bytes) {
    const pool_tag* worst = NULL;

    *by = limit - 1;

    for (ULONG i = 0; i < after->count; i++) {
        const pool_tag *a = &after->tags[i], *b = find(before, a->tag);
        LONG d = alive(a) - (b ? alive(b) : 0);

        if (!memcmp(a->tag, "MPte", 4)) /* Windows' memory manager's own: it grows on NTFS, too */
            continue;

        if ((!only || !memcmp(a->tag, only, 4)) && d > *by) {
            worst = a;
            *by = d;
            *bytes = (SSIZE_T)(a->paged_used + a->nonpaged_used) - (b ? (SSIZE_T)(b->paged_used + b->nonpaged_used)
                                                                    : 0);
        }
    }

    return worst;
}

static void settle(void) {
    HANDLE v = CreateFileW(volume, GENERIC_READ | GENERIC_WRITE, ALL, NULL, OPEN_EXISTING, 0, NULL);

    FlushFileBuffers(v);
    done(v);
}

/* makes the request n times; whether a tag (only: this one) grew with it, after some time for what's freed later */
static bool leaks(void (*run)(int), int n, char tag[5], LONG* by, SSIZE_T* bytes) {
    pool_tags *before, *after;
    const pool_tag* worst;

    settle();

    before = snapshot();

    for (int i = 0; i < n; i++)
        run(i);

    for (int wait = 0;; wait++) {
        settle();

        after = snapshot();
        worst = grown(before, after, tag[0] ? tag : NULL, n * 9 / 10, by, bytes);

        if (!worst || wait == 8)
            break;

        free(after);
        Sleep(1000);
    }

    if (worst)
        memcpy(tag, worst->tag, 4);

    free(before);
    free(after);

    return worst != NULL;
}

int wmain(int argc, wchar_t** argv) {
    int n = argc > 2 ? _wtoi(argv[2]) : 0;
    char word[64] = "";

    if (n <= 0) {
        printf("usage: pool <directory> <times> [word]\n");

        return 2;
    }

    if (argc > 3)
        snprintf(word, sizeof(word), "%ls", argv[3]);

    _snwprintf(dir, MAX_PATH, L"%ls", argv[1]);
    _snwprintf(volume, 8, L"\\\\.\\%lc:", dir[0]);
    CreateDirectoryW(dir, NULL);
    CreateDirectoryW(at(L"folder"), NULL);
    done(rw(L"folder\\in folder"));
    done(rw(L"readonly"));
    SetFileAttributesW(at(L"readonly"), FILE_ATTRIBUTE_READONLY);
    done(rw(L"hidden"));
    SetFileAttributesW(at(L"hidden"), FILE_ATTRIBUTE_HIDDEN | FILE_ATTRIBUTE_SYSTEM);
    CreateSymbolicLinkW(at(L"to folder"), L"folder", SYMBOLIC_LINK_FLAG_DIRECTORY);

    for (wchar_t c = L'a'; c <= L'z'; c++) {
        wchar_t name[32];
        HANDLE h;
        DWORD got;

        _snwprintf(name, 32, c == L'a' ? L"a" : L"%lc some file", c);

        h = rw(name);

        WriteFile(h, buf, 3000, &got, NULL);
        done(h);
    }

    for (size_t r = 0; r < sizeof(requests) / sizeof(*requests); r++) {
        char tag[5] = "";
        LONG by;
        SSIZE_T bytes;

        if (word[0] && !strstr(requests[r].name, word))
            continue;

        for (int i = 0; i < 20; i++) /* what the first ones need stays */
            requests[r].run(i);

        if (leaks(requests[r].run, n, tag, &by, &bytes) && leaks(requests[r].run, n, tag, &by, &bytes) &&
            leaks(requests[r].run, n, tag, &by, &bytes))
            printf("LEAK %s: %.4s %ld in %d, %lld bytes\n", requests[r].name, tag, by, n, (long long)bytes);

        fflush(stdout);
    }

    /* the harness doesn't compare links to folders and streams (a link is a file on ext4, whose links don't say to what) */
    if (!RemoveDirectoryW(at(L"to folder")))
        DeleteFileW(at(L"to folder"));

    DeleteFileW(at(L"a:stream"));
    printf("POOL_DONE\n");

    return 0;
}
