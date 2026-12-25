/* SPDX-License-Identifier: LGPL-2.1-or-later
 * Copyright (C) 2026 Dénes Tornyi */

/* Requests as no sensible program would make them, for test F45: any program may, and Windows has to survive it.
 *
 *   anyreq <directory> <seed> <seconds> [\Device\Name of a control device]...
 *
 * Threads open files, streams and folders in the directory, its volume and the control devices, and send them random
 * requests: control codes, information of every class, EAs, security, listings, locks, reads, writes. Their buffers are
 * good ones, none at all, too short, not writable, the kernel's, or taken away by another thread in the middle of the
 * request; what is in them is random, too.
 *
 * Prints "STUCK <request>" for one that doesn't end, although it was cancelled, how long each thread's slowest one took
 * and ANYREQ_DONE in the end.
 */

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winioctl.h>
#include <winternl.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <wchar.h>

#define THREADS 6
#define ROOM 0x10000 /* of each kind of buffer */
#define PATIENCE 20  /* seconds without a request ending */
#define ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)
#define COUNT(a) (sizeof(a) / sizeof((a)[0]))
#define INFO_RENAME 10
#define INFO_LINK 11
#define INFO_RENAME_EX 65
#define INFO_LINK_EX 72

NTSTATUS NTAPI NtQueryEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, BOOLEAN, PVOID, ULONG, PULONG, BOOLEAN);
NTSTATUS NTAPI NtSetEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG);
NTSTATUS NTAPI NtQueryDirectoryFile(HANDLE, HANDLE, PIO_APC_ROUTINE, PVOID, PIO_STATUS_BLOCK, PVOID, ULONG, ULONG,
                                    BOOLEAN, PUNICODE_STRING, BOOLEAN);
NTSTATUS NTAPI NtQuerySecurityObject(HANDLE, SECURITY_INFORMATION, PSECURITY_DESCRIPTOR, ULONG, PULONG);
NTSTATUS NTAPI NtSetSecurityObject(HANDLE, SECURITY_INFORMATION, PSECURITY_DESCRIPTOR);
NTSTATUS NTAPI NtNotifyChangeDirectoryFile(HANDLE, HANDLE, PIO_APC_ROUTINE, PVOID, PIO_STATUS_BLOCK, PVOID, ULONG,
                                           ULONG, BOOLEAN);
NTSTATUS NTAPI NtLockFile(HANDLE, HANDLE, PIO_APC_ROUTINE, PVOID, PIO_STATUS_BLOCK, PLARGE_INTEGER, PLARGE_INTEGER,
                          ULONG, BOOLEAN, BOOLEAN);
NTSTATUS NTAPI NtUnlockFile(HANDLE, PIO_STATUS_BLOCK, PLARGE_INTEGER, PLARGE_INTEGER, ULONG);
NTSTATUS NTAPI NtReadFile(HANDLE, HANDLE, PIO_APC_ROUTINE, PVOID, PIO_STATUS_BLOCK, PVOID, ULONG, PLARGE_INTEGER,
                          PULONG);
NTSTATUS NTAPI NtWriteFile(HANDLE, HANDLE, PIO_APC_ROUTINE, PVOID, PIO_STATUS_BLOCK, PVOID, ULONG, PLARGE_INTEGER,
                           PULONG);
NTSTATUS NTAPI NtFsControlFile(HANDLE, HANDLE, PIO_APC_ROUTINE, PVOID, PIO_STATUS_BLOCK, ULONG, PVOID, ULONG, PVOID,
                               ULONG);
NTSTATUS NTAPI NtCancelIoFile(HANDLE, PIO_STATUS_BLOCK);
NTSTATUS NTAPI NtFlushBuffersFile(HANDLE, PIO_STATUS_BLOCK);

typedef struct {
    uint64_t random;
    int number;
    uint8_t *good, *constant, *going; /* going: another thread takes it away, and gives it back */
    REQUEST_OPLOCK_INPUT_BUFFER oplock;
    IO_STATUS_BLOCK iosb;
    HANDLE event, other; /* other: a file's handle, for requests that take one */
    wchar_t path[MAX_PATH];
    volatile LONG done;    /* requests */
    volatile LONG64 since; /* the time when the last one ended */
    char now[160];         /* what it is doing */
    char slowest[160];     /* what took the longest */
    LONG64 longest;        /* and how long, in ms */
    LONG fine;             /* those that succeeded */
} worker;

static worker workers[THREADS];
static const wchar_t* dir;
static wchar_t** devices;
static int ndevices;
static volatile LONG over;

/* the file systems' control codes that do something; the others are tried with random numbers */
static const ULONG fs_codes[] = {
    FSCTL_REQUEST_OPLOCK_LEVEL_1, FSCTL_REQUEST_OPLOCK_LEVEL_2, FSCTL_REQUEST_BATCH_OPLOCK, FSCTL_OPLOCK_BREAK_ACKNOWLEDGE,
    FSCTL_OPBATCH_ACK_CLOSE_PENDING, FSCTL_OPLOCK_BREAK_NOTIFY, FSCTL_LOCK_VOLUME, FSCTL_UNLOCK_VOLUME, FSCTL_DISMOUNT_VOLUME,
    FSCTL_IS_VOLUME_MOUNTED, FSCTL_IS_PATHNAME_VALID, FSCTL_MARK_VOLUME_DIRTY, FSCTL_GET_COMPRESSION, FSCTL_SET_COMPRESSION,
    FSCTL_OPLOCK_BREAK_ACK_NO_2, FSCTL_INVALIDATE_VOLUMES, FSCTL_REQUEST_FILTER_OPLOCK, FSCTL_FILESYSTEM_GET_STATISTICS,
    FSCTL_GET_NTFS_VOLUME_DATA, FSCTL_GET_NTFS_FILE_RECORD, FSCTL_GET_VOLUME_BITMAP, FSCTL_GET_RETRIEVAL_POINTERS,
    FSCTL_MOVE_FILE, FSCTL_IS_VOLUME_DIRTY, FSCTL_ALLOW_EXTENDED_DASD_IO, FSCTL_FIND_FILES_BY_SID, FSCTL_SET_OBJECT_ID,
    FSCTL_GET_OBJECT_ID, FSCTL_DELETE_OBJECT_ID, FSCTL_SET_REPARSE_POINT, FSCTL_GET_REPARSE_POINT, FSCTL_DELETE_REPARSE_POINT,
    FSCTL_ENUM_USN_DATA, FSCTL_SECURITY_ID_CHECK, FSCTL_READ_USN_JOURNAL, FSCTL_SET_OBJECT_ID_EXTENDED,
    FSCTL_CREATE_OR_GET_OBJECT_ID, FSCTL_SET_SPARSE, FSCTL_SET_ZERO_DATA, FSCTL_QUERY_ALLOCATED_RANGES,
    FSCTL_READ_FILE_USN_DATA, FSCTL_WRITE_USN_CLOSE_RECORD, FSCTL_EXTEND_VOLUME, FSCTL_QUERY_USN_JOURNAL, FSCTL_MARK_HANDLE,
    FSCTL_RECALL_FILE, FSCTL_FILE_PREFETCH, FSCTL_SET_ZERO_ON_DEALLOCATION, FSCTL_LOOKUP_STREAM_FROM_CLUSTER,
    FSCTL_REQUEST_OPLOCK, FSCTL_GET_INTEGRITY_INFORMATION, FSCTL_SET_INTEGRITY_INFORMATION, FSCTL_QUERY_FILE_REGIONS,
    FSCTL_DUPLICATE_EXTENTS_TO_FILE, 0x98348 /* ..._EX */, 0x90390 /* FSCTL_QUERY_VOLUME_CONTAINER_STATE */,
    0x903bc /* FSCTL_GET_RETRIEVAL_POINTER_BASE */, 0x903d3 /* FSCTL_GET_RETRIEVAL_POINTERS_AND_REFCOUNT */,
};

/* what is asked of volumes and disks */
static const ULONG io_codes[] = {
    0x4d0008 /* MOUNTDEV_QUERY_DEVICE_NAME */, 0x4d000c /* ..._SUGGESTED_LINK_NAME */, 0x4d0018 /* ..._STABLE_GUID */,
    0x4d0000 /* ..._UNIQUE_ID */, IOCTL_DISK_IS_WRITABLE, IOCTL_DISK_GET_DRIVE_GEOMETRY, IOCTL_DISK_GET_DRIVE_GEOMETRY_EX,
    IOCTL_DISK_GET_LENGTH_INFO, IOCTL_DISK_GET_PARTITION_INFO, IOCTL_DISK_GET_PARTITION_INFO_EX, IOCTL_DISK_CHECK_VERIFY,
    IOCTL_DISK_GET_DRIVE_LAYOUT_EX, IOCTL_DISK_VERIFY, IOCTL_DISK_MEDIA_REMOVAL, IOCTL_STORAGE_CHECK_VERIFY,
    IOCTL_STORAGE_CHECK_VERIFY2, IOCTL_STORAGE_GET_DEVICE_NUMBER, IOCTL_STORAGE_GET_HOTPLUG_INFO, IOCTL_STORAGE_QUERY_PROPERTY,
    IOCTL_STORAGE_MANAGE_DATA_SET_ATTRIBUTES, IOCTL_STORAGE_GET_MEDIA_TYPES, IOCTL_STORAGE_GET_MEDIA_TYPES_EX,
    IOCTL_VOLUME_GET_VOLUME_DISK_EXTENTS, IOCTL_VOLUME_ONLINE, IOCTL_VOLUME_OFFLINE, IOCTL_VOLUME_IS_CLUSTERED,
    IOCTL_VOLUME_GET_GPT_ATTRIBUTES, 0x56002c /* VOLUME_QUERY_VOLUME_NUMBER */, 0x70048, 0x700a0,
};

static uint64_t rnd(worker* w) {
    w->random ^= w->random << 13;
    w->random ^= w->random >> 7;
    w->random ^= w->random << 17;

    return w->random * 0x2545f4914f6cdd1dull;
}

static uint32_t below(worker* w, uint32_t n) {
    return (uint32_t)((rnd(w) >> 32) % n);
}

static uint64_t number(worker* w) {
    static const uint64_t special[] = {0, 1, 2, 8, 0x1000, 0xffff, 0x10000, 0x7fffffff, 0x80000000, 0xffffffff,
                                       0x100000000,
                                       0x10000000000, 0x7ffffffffffff000, INT64_MAX, 0x8000000000000000, UINT64_MAX - 0xfff,
                                       UINT64_MAX - 1, UINT64_MAX};

    switch (below(w, 4)) {
        case 0:
            return special[below(w, COUNT(special))];
        case 1:
            return below(w, 64);
        case 2:
            return (uint64_t)below(w, 256) * 0x1000;
        default:
            return rnd(w) >> below(w, 64);
    }
}

static ULONG length(worker* w) {
    switch (below(w, 6)) {
        case 0:
            return below(w, 8);
        case 1:
            return below(w, 2) ? ROOM : 0xffffffff - below(w, 16);
        case 2:
            return below(w, ROOM);
        default:
            return below(w, 300);
    }
}

/* Something to read or write: size bytes may be there, or not. */
static uint8_t* buffer(worker* w, ULONG size) {
    ULONG used = min(size, ROOM);
    uint8_t* p;

    switch (below(w, 12)) {
        case 0:
            return NULL;
        case 1:
            return w->constant + ROOM - used;
        case 2:
        case 3:
            return w->going + ROOM - used;
        case 4:
            return (uint8_t*)(0xfffff78000000000ull + below(w, 0x1000)); /* mapped, but the kernel's */
        case 5:
            return (uint8_t*)(0xffff800000000000ull + (rnd(w) >> 20));
        case 6:
            return w->good + ROOM - below(w, used + 1); /* ends too early */
        default:
            p = w->good + ROOM - used; /* ends where nothing more is */

            if (below(w, 4))
                p = (uint8_t*)((uintptr_t)p & ~(uintptr_t)15);

            break;
    }

    switch (below(w, 4)) {
        case 0:
            memset(p, below(w, 2) ? 0 : 0xff, used);

            break;
        case 1:
            for (ULONG i = 0; i + 8 <= used && i < 4096; i += 8)
                *(uint64_t UNALIGNED*)(p + i) = number(w);

            break;
        case 2:
            for (ULONG i = 0; i + 4 <= used && i < 4096; i += 4)
                *(uint32_t UNALIGNED*)(p + i) = (uint32_t)number(w);

            break;
        default:
            for (ULONG i = 0; i < used && i < 4096; i++)
                p[i] = (uint8_t)rnd(w);

            break;
    }

    if (used >= 8 && !below(w, 3))
        *(uint64_t UNALIGNED*)p = (uintptr_t)w->other;

    return p;
}

static const wchar_t* any_name(worker* w) {
    static const wchar_t* names[] = {L"file1", L"file2", L"file3", L"file4", L"sparse", L"folder", L"folder\\inner",
                                     L"file1:stream",
                                     L"file2:other", L"folder:stream", L"file3:DOSATTRIB", L"file4:EA", L"file5:a"};

    return names[below(w, COUNT(names))];
}

/* FILE_RENAME_INFORMATION and FILE_LINK_INFORMATION that make sense, but perhaps for their name's length */
static uint8_t* new_name(worker* w, ULONG* size) {
    uint8_t* p = w->good;
    wchar_t name[MAX_PATH];
    ULONG len;

    _snwprintf(name, MAX_PATH, L"\\??\\%ls\\%ls", dir, any_name(w));

    len = (ULONG)wcslen(name) * sizeof(wchar_t);

    memset(p, 0, 24);

    *(ULONG*)p = below(w, 2) ? 1 : below(w, 0x80);
    *(ULONG*)(p + 16) = below(w, 4) ? len : (ULONG)number(w);

    memcpy(p + 20, name, len + sizeof(wchar_t));

    *size = below(w, 8) ? 24 + len : below(w, 24 + len);

    return p;
}

static void unicode(UNICODE_STRING* us, wchar_t* s) {
    us->Buffer = s;
    us->Length = (USHORT)(wcslen(s) * sizeof(wchar_t));
    us->MaximumLength = us->Length + sizeof(wchar_t);
}

static HANDLE open_any(worker* w, bool* folder, bool* main) {
    static const ACCESS_MASK access[] = {MAXIMUM_ALLOWED, GENERIC_READ, GENERIC_READ | GENERIC_WRITE | DELETE,
                                         FILE_READ_ATTRIBUTES, 0,
                                         FILE_WRITE_ATTRIBUTES, FILE_READ_EA | FILE_WRITE_EA};

    HANDLE h = NULL;
    UNICODE_STRING us;
    OBJECT_ATTRIBUTES oa;
    IO_STATUS_BLOCK iosb;
    LARGE_INTEGER size;
    ULONG options = 0, disposition = FILE_OPEN_IF, what = below(w, 20);
    NTSTATUS Status;

    *folder = *main = false;

    if (what == 0)
        _snwprintf(w->path, MAX_PATH, L"\\??\\%.2ls", dir);
    else if (what == 1)
        _snwprintf(w->path, MAX_PATH, L"\\??\\%.3ls", dir);
    else if (what == 2 && ndevices > 0)
        _snwprintf(w->path, MAX_PATH, L"%ls", devices[below(w, (uint32_t)ndevices)]);
    else if (what == 3) {
        _snwprintf(w->path, MAX_PATH, L"\\??\\%ls", dir);

        *main = true;
    } else {
        const wchar_t* name = any_name(w);

        _snwprintf(w->path, MAX_PATH, L"\\??\\%ls\\%ls", dir, name);

        if (wcscmp(name, L"folder") == 0) {
            *folder = true;
            options |= FILE_DIRECTORY_FILE;
        }
    }

    if (what <= 3)
        disposition = FILE_OPEN;

    *folder |= what == 1 || what == 3;

    if (!below(w, 6))
        options |= FILE_NO_INTERMEDIATE_BUFFERING;

    if (!below(w, 6))
        options |= FILE_WRITE_THROUGH;

    if (!below(w, 12) && !*main)
        options |= FILE_DELETE_ON_CLOSE;

    if (!below(w, 4))
        options |= FILE_OPEN_REPARSE_POINT;

    unicode(&us, w->path);
    InitializeObjectAttributes(&oa, &us, OBJ_CASE_INSENSITIVE, NULL, NULL);

    size.QuadPart = below(w, 8) ? 0 : (LONGLONG)number(w);

    Status = NtCreateFile(&h, access[below(w, COUNT(access))] | (options & FILE_DELETE_ON_CLOSE ? DELETE : 0), &oa,
                          &iosb, &size, FILE_ATTRIBUTE_NORMAL, below(w, 10) ? ALL : below(w, 8), disposition, options,
                          NULL, 0);

    return NT_SUCCESS(Status) ? h : NULL;
}

static void request(worker* w, HANDLE h, bool folder, bool main) {
    ULONG in = length(w), out = length(w), code = 0, kind = below(w, 24), needed;
    LARGE_INTEGER at, len;
    UNICODE_STRING us;
    NTSTATUS Status;
    uint8_t* p;

    at.QuadPart = (LONGLONG)number(w);
    len.QuadPart = (LONGLONG)number(w);
    w->iosb.Status = STATUS_PENDING;

    ResetEvent(w->event);

#define NOW(what) _snprintf(w->now, sizeof(w->now), "%s %lx, %lx and %lx bytes, at %llx for %llx, of %ls", what, code, in, out, \
                              (unsigned long long)at.QuadPart, (unsigned long long)len.QuadPart, w->path)

    if (kind < 8) {
        switch (below(w, 8)) {
            case 0: /* any at all */
                code = CTL_CODE(below(w, 2) ? FILE_DEVICE_FILE_SYSTEM : FILE_DEVICE_UNKNOWN, below(w, 0x200),
                                below(w, 4), below(w, 4));

                break;
            case 1:
            case 2: /* WinBtrfs' own: the methods they have, and others */
                code = CTL_CODE(FILE_DEVICE_UNKNOWN, 0x829 + below(w, 0x24), below(w, 4),
                                below(w, 4) ? 0 : FILE_READ_ACCESS);

                break;
            default:
                code = fs_codes[below(w, COUNT(fs_codes))];
        }

        p = buffer(w, in);

        if (code == FSCTL_REQUEST_OPLOCK) {
            /* only requests, no acknowledgements: some of those crash Windows' own FsRtlpAcknowledgeOplockBreakByCacheFlags,
             * on NTFS, too */
            w->oplock = (REQUEST_OPLOCK_INPUT_BUFFER){1, sizeof(w->oplock), below(w, 8),
                                                      REQUEST_OPLOCK_INPUT_FLAG_REQUEST};

            p = (uint8_t*)&w->oplock;
            in = below(w, 4) ? sizeof(w->oplock) : below(w, sizeof(w->oplock));
        }

        NOW("fsctl");

        Status = NtFsControlFile(h, w->event, NULL, NULL, &w->iosb, code, p, in, buffer(w, out), out);
    } else if (kind < 10) {
        code = below(w, 4) ? io_codes[below(w, COUNT(io_codes))]
                           : CTL_CODE(below(w, 2) ? FILE_DEVICE_UNKNOWN : FILE_DEVICE_DISK,
                                      0x800 * below(w, 2) + below(w, 0x60), below(w, 4), 0);

        NOW("ioctl");

        Status = NtDeviceIoControlFile(h, w->event, NULL, NULL, &w->iosb, code, buffer(w, in), in, buffer(w, out), out);
    } else if (kind < 13) {
        code = below(w, 85);

        NOW("query information");

        Status = NtQueryInformationFile(h, &w->iosb, buffer(w, out), out, (FILE_INFORMATION_CLASS)code);
    } else if (kind < 16) {
        code = below(w, 4) ? below(w, 85)
            : (ULONG[]){INFO_RENAME, INFO_LINK, INFO_RENAME_EX, INFO_LINK_EX}[below(w, 4)];

        p = (code == INFO_RENAME || code == INFO_LINK || code == INFO_RENAME_EX || code == INFO_LINK_EX) && below(w, 4)
                ? new_name(w, &in) : buffer(w, in);

        if (main) /* the directory stays where it is */
            return;

        at.QuadPart = p == w->good && in >= 8 ? *(LONGLONG*)p : 0;

        NOW("set information");

        Status = NtSetInformationFile(h, &w->iosb, p, in, (FILE_INFORMATION_CLASS)code);
    } else if (kind == 16) {
        code = below(w, 16);

        NOW("volume information");

        Status = below(w, 4)
            ? NtQueryVolumeInformationFile(h, &w->iosb, buffer(w, out), out, (FS_INFORMATION_CLASS)code)
                             : NtSetVolumeInformationFile(h, &w->iosb, buffer(w, in), in, (FILE_INFORMATION_CLASS)code);
    } else if (kind == 17) {
        in %= 1024;

        NOW("EAs");

        Status = below(w, 2)
            ? NtQueryEaFile(h, &w->iosb, buffer(w, out), out, below(w, 2), below(w, 2) ? NULL : buffer(w, in), in,
                            below(w, 2) ? NULL : (ULONG*)w->good, below(w, 2))
                             : NtSetEaFile(h, &w->iosb, buffer(w, in), in);
    } else if (kind == 18) {
        code = below(w, 0x200);

        NOW("security");

        if (below(w, 2) || main)
            Status = NtQuerySecurityObject(h, code, buffer(w, out), out, &needed);
        else {
            /* a real descriptor, with random damage */
            Status = NtQuerySecurityObject(h, 7, w->good, ROOM, &needed);

            if (!NT_SUCCESS(Status) || needed == 0 || needed > ROOM)
                return;

            for (ULONG i = below(w, 3); i > 0; i--)
                w->good[below(w, needed)] = (uint8_t)rnd(w);

            Status = NtSetSecurityObject(h, code & 7, w->good);
        }

        w->iosb.Status = Status; /* (no status block, and never pending) */
    } else if (kind < 21 && folder) {
        wchar_t* patterns[] = {L"*", L"file?", L"f<", L"", L"no such", L"FILE1", L"\"*>"};

        unicode(&us, patterns[below(w, COUNT(patterns))]);

        if (!below(w, 6))
            us.Length = (USHORT)rnd(w);

        if (below(w, 4)) {
            code = 1 + below(w, 85);

            NOW("list");

            Status = NtQueryDirectoryFile(h, w->event, NULL, NULL, &w->iosb, buffer(w, out), out, code, below(w, 2),
                                          below(w, 2) ? NULL : &us, below(w, 2));
        } else {
            code = below(w, 0x1000);

            NOW("notify");

            Status = NtNotifyChangeDirectoryFile(h, w->event, NULL, NULL, &w->iosb, buffer(w, out), out, code,
                                                 below(w, 2));
        }
    } else if (kind == 21) {
        NOW("lock");

        Status = below(w, 3)
            ? NtLockFile(h, w->event, NULL, NULL, &w->iosb, &at, &len, (ULONG)rnd(w), below(w, 2), below(w, 2))
                             : NtUnlockFile(h, &w->iosb, &at, &len, (ULONG)rnd(w));
    } else if (kind == 22) {
        out %= ROOM + 1;

        NOW("read");

        Status = NtReadFile(h, w->event, NULL, NULL, &w->iosb, buffer(w, out), out, &at, NULL);
    } else {
        in %= ROOM + 1;

        if (!below(w, 16)) {
            NOW("flush");

            Status = NtFlushBuffersFile(h, &w->iosb);
        } else {
            NOW("write");

            Status = NtWriteFile(h, w->event, NULL, NULL, &w->iosb, buffer(w, in), in, &at, NULL);
        }
    }

    if (Status == STATUS_PENDING) {
        if (WaitForSingleObject(w->event, below(w, 20)) == WAIT_TIMEOUT) {
            IO_STATUS_BLOCK iosb;

            NtCancelIoFile(h, &iosb); /* waits until it has ended */
            WaitForSingleObject(w->event, INFINITE);
        }

        Status = w->iosb.Status;
    }

    if (NT_SUCCESS(Status))
        w->fine++;
}

static void done(worker* w, LONG requests) {
    LONG64 now = (LONG64)GetTickCount64();

    if (now - w->since > w->longest) {
        w->longest = now - w->since;

        memcpy(w->slowest, w->now, sizeof(w->slowest));
    }

    InterlockedAdd(&w->done, requests);
    InterlockedExchange64(&w->since, now);
}

static DWORD WINAPI work(void* param) {
    worker* w = param;

    while (!over) {
        bool folder, main;
        HANDLE h;

        strcpy(w->now, "open");

        h = open_any(w, &folder, &main);

        if (!h) {
            /* it may be a file that nobody may open any more, by our own doing: make room for a new one */
            if (!below(w, 8)) {
                SetFileAttributesW(w->path + 4, FILE_ATTRIBUTE_NORMAL);

                if (w->path[0] == '\\' && w->path[1] == '?')
                    DeleteFileW(w->path + 4);
            }

            done(w, 1);

            continue;
        }

        for (uint32_t n = 1 + below(w, 12); n > 0 && !over; n--) {
            request(w, h, folder, main);
            done(w, 1);
        }

        _snprintf(w->now, sizeof(w->now), "close of %ls", w->path);
        CloseHandle(h);
        done(w, 0);
    }

    return 0;
}

static DWORD WINAPI take_away(void* param) {
    DWORD old;
    unsigned int n = 0;

    (void)param;

    while (!over) {
        for (int i = 0; i < THREADS; i++)
            VirtualProtect(workers[i].going, ROOM,
                           n % 3 == 0 ? PAGE_NOACCESS : n % 3 == 1 ? PAGE_READONLY : PAGE_READWRITE, &old);

        if (++n % 16 == 0)
            Sleep(0);
    }

    return 0;
}

int wmain(int argc, wchar_t** argv) {
    HANDLE threads[THREADS + 1];
    uint64_t seed, end;
    LONG all = 0, fine = 0;
    bool stuck = false;
    DWORD old;

    if (argc < 4)
        return 2;

    setvbuf(stdout, NULL, _IONBF, 0);

    dir = argv[1];
    seed = wcstoull(argv[2], NULL, 10);
    end = GetTickCount64() + 1000 * wcstoull(argv[3], NULL, 10);
    devices = argv + 4;
    ndevices = argc - 4;

    for (int i = 0; i < THREADS; i++) {
        worker* w = &workers[i];
        wchar_t path[MAX_PATH];

        w->number = i;
        w->random = (seed + 1) * 0x9e3779b97f4a7c15ull + (uint64_t)i * 0xbf58476d1ce4e5b9ull + 1;
        w->good = VirtualAlloc(NULL, ROOM + 0x10000, MEM_RESERVE, PAGE_NOACCESS); /* (nothing behind it) */
        w->good = VirtualAlloc(w->good, ROOM, MEM_COMMIT, PAGE_READWRITE);
        w->constant = VirtualAlloc(NULL, ROOM, MEM_RESERVE | MEM_COMMIT, PAGE_READWRITE);
        w->going = VirtualAlloc(NULL, ROOM, MEM_RESERVE | MEM_COMMIT, PAGE_READWRITE);
        w->event = CreateEventW(NULL, TRUE, FALSE, NULL);
        w->since = (LONG64)GetTickCount64();

        _snwprintf(path, MAX_PATH, L"%ls\\other%d", dir, i);

        w->other = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, ALL, NULL, OPEN_ALWAYS, 0, NULL);

        if (!w->good || !w->constant || !w->going || !w->event || w->other == INVALID_HANDLE_VALUE) {
            printf("couldn't start: error %lu\n", GetLastError());

            return 1;
        }

        for (int j = 0; j < ROOM; j++)
            w->constant[j] = w->going[j] = (uint8_t)rnd(w);

        WriteFile(w->other, w->constant, ROOM, &old, NULL);
        VirtualProtect(w->constant, ROOM, PAGE_READONLY, &old);
    }

    for (int i = 0; i < THREADS; i++)
        threads[i] = CreateThread(NULL, 0, work, &workers[i], 0, NULL);

    threads[THREADS] = CreateThread(NULL, 0, take_away, NULL, 0, NULL);

    for (bool stopping = false; !stopping || WaitForMultipleObjects(THREADS, threads, TRUE, 0) == WAIT_TIMEOUT;) {
        Sleep(500);

        for (int i = 0; i < THREADS; i++) {
            if (WaitForSingleObject(threads[i], 0) == WAIT_TIMEOUT &&
                (LONG64)GetTickCount64() - workers[i].since > PATIENCE * 1000) {
                printf("STUCK %s\n", workers[i].now);

                stuck = true;
            }
        }

        if (stuck)
            Sleep(INFINITE); /* the test looks at what it does */

        if (GetTickCount64() >= end) {
            stopping = true;

            InterlockedExchange(&over, 1);
        }
    }

    for (int i = 0; i < THREADS; i++) {
        all += workers[i].done;
        fine += workers[i].fine;

        if (workers[i].longest >= 1000)
            printf("%lld ms: %s\n", (long long)workers[i].longest, workers[i].slowest);
    }

    printf("%ld requests, of which %ld succeeded\n", all, fine);
    printf("ANYREQ_DONE\n");
    TerminateProcess(GetCurrentProcess(), 0);

    return 0;
}
