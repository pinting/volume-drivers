// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Sends the requests.

#include "anyreq.h"

#define INFO_RENAME 10
#define INFO_LINK 11
#define INFO_RENAME_EX 65
#define INFO_LINK_EX 72
#define NOTHING_SENT ((NTSTATUS)0xC0000120) // STATUS_CANCELLED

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

// Control codes that the filesystems implement. All others are only covered by random numbers.
static const ULONG fs_codes[] = {
    FSCTL_REQUEST_OPLOCK_LEVEL_1, FSCTL_REQUEST_OPLOCK_LEVEL_2, FSCTL_REQUEST_BATCH_OPLOCK,
    FSCTL_OPLOCK_BREAK_ACKNOWLEDGE, FSCTL_OPBATCH_ACK_CLOSE_PENDING, FSCTL_OPLOCK_BREAK_NOTIFY, FSCTL_LOCK_VOLUME,
    FSCTL_UNLOCK_VOLUME, FSCTL_DISMOUNT_VOLUME, FSCTL_IS_VOLUME_MOUNTED, FSCTL_IS_PATHNAME_VALID,
    FSCTL_MARK_VOLUME_DIRTY, FSCTL_GET_COMPRESSION, FSCTL_SET_COMPRESSION, FSCTL_OPLOCK_BREAK_ACK_NO_2,
    FSCTL_INVALIDATE_VOLUMES, FSCTL_REQUEST_FILTER_OPLOCK, FSCTL_FILESYSTEM_GET_STATISTICS,
    FSCTL_GET_NTFS_VOLUME_DATA, FSCTL_GET_NTFS_FILE_RECORD, FSCTL_GET_VOLUME_BITMAP, FSCTL_GET_RETRIEVAL_POINTERS,
    FSCTL_MOVE_FILE, FSCTL_IS_VOLUME_DIRTY, FSCTL_ALLOW_EXTENDED_DASD_IO, FSCTL_FIND_FILES_BY_SID,
    FSCTL_SET_OBJECT_ID, FSCTL_GET_OBJECT_ID, FSCTL_DELETE_OBJECT_ID, FSCTL_SET_REPARSE_POINT,
    FSCTL_GET_REPARSE_POINT, FSCTL_DELETE_REPARSE_POINT, FSCTL_ENUM_USN_DATA, FSCTL_SECURITY_ID_CHECK,
    FSCTL_READ_USN_JOURNAL, FSCTL_SET_OBJECT_ID_EXTENDED, FSCTL_CREATE_OR_GET_OBJECT_ID, FSCTL_SET_SPARSE,
    FSCTL_SET_ZERO_DATA, FSCTL_QUERY_ALLOCATED_RANGES, FSCTL_READ_FILE_USN_DATA, FSCTL_WRITE_USN_CLOSE_RECORD,
    FSCTL_EXTEND_VOLUME, FSCTL_QUERY_USN_JOURNAL, FSCTL_MARK_HANDLE, FSCTL_RECALL_FILE, FSCTL_FILE_PREFETCH,
    FSCTL_SET_ZERO_ON_DEALLOCATION, FSCTL_LOOKUP_STREAM_FROM_CLUSTER, FSCTL_REQUEST_OPLOCK,
    FSCTL_GET_INTEGRITY_INFORMATION, FSCTL_SET_INTEGRITY_INFORMATION, FSCTL_QUERY_FILE_REGIONS,
    FSCTL_DUPLICATE_EXTENTS_TO_FILE,
    0x98348, // FSCTL_DUPLICATE_EXTENTS_TO_FILE_EX
    0x90390, // FSCTL_QUERY_VOLUME_CONTAINER_STATE
    0x903bc, // FSCTL_GET_RETRIEVAL_POINTER_BASE
    0x903d3, // FSCTL_GET_RETRIEVAL_POINTERS_AND_REFCOUNT
};

// Control codes for volumes and disks.
static const ULONG io_codes[] = {
    IOCTL_DISK_IS_WRITABLE, IOCTL_DISK_GET_DRIVE_GEOMETRY, IOCTL_DISK_GET_DRIVE_GEOMETRY_EX,
    IOCTL_DISK_GET_LENGTH_INFO, IOCTL_DISK_GET_PARTITION_INFO, IOCTL_DISK_GET_PARTITION_INFO_EX,
    IOCTL_DISK_CHECK_VERIFY, IOCTL_DISK_GET_DRIVE_LAYOUT_EX, IOCTL_DISK_VERIFY, IOCTL_DISK_MEDIA_REMOVAL,
    IOCTL_STORAGE_CHECK_VERIFY, IOCTL_STORAGE_CHECK_VERIFY2, IOCTL_STORAGE_GET_DEVICE_NUMBER,
    IOCTL_STORAGE_GET_HOTPLUG_INFO, IOCTL_STORAGE_QUERY_PROPERTY, IOCTL_STORAGE_MANAGE_DATA_SET_ATTRIBUTES,
    IOCTL_STORAGE_GET_MEDIA_TYPES, IOCTL_STORAGE_GET_MEDIA_TYPES_EX, IOCTL_VOLUME_GET_VOLUME_DISK_EXTENTS,
    IOCTL_VOLUME_ONLINE, IOCTL_VOLUME_OFFLINE, IOCTL_VOLUME_IS_CLUSTERED, IOCTL_VOLUME_GET_GPT_ATTRIBUTES, 0x70048,
    0x700a0,
    0x4d0008, // MOUNTDEV_QUERY_DEVICE_NAME
    0x4d000c, // MOUNTDEV_QUERY_SUGGESTED_LINK_NAME
    0x4d0018, // MOUNTDEV_QUERY_STABLE_GUID
    0x4d0000, // MOUNTDEV_QUERY_UNIQUE_ID
    0x56002c, // VOLUME_QUERY_VOLUME_NUMBER
};

typedef struct {
    worker* w;
    HANDLE h;
    target what;
    ULONG in, out; // sizes of the buffers
    ULONG code;
    LARGE_INTEGER at, length;
} request;

// Records what the thread is about to do, so that it can be reported.
static void note(const request* r, const char* what) {
    worker* w = r->w;

    _snprintf(w->now, sizeof(w->now) - 1, "%s %lx, %lx and %lx bytes, at %llx for %llx, of %ls", what, r->code, r->in,
              r->out, r->at.QuadPart, r->length.QuadPart, w->path);
}

static ULONG choose_fs_code(worker* w) {
    switch (below(w, 8)) {
        case 0: // completely random
            return CTL_CODE(below(w, 2) ? FILE_DEVICE_FILE_SYSTEM : FILE_DEVICE_UNKNOWN, below(w, 0x200), below(w, 4),
                            below(w, 4));
        case 1:
        case 2: // WinBtrfs' own codes, with both the correct method and other ones
            return CTL_CODE(FILE_DEVICE_UNKNOWN, 0x829 + below(w, 0x24), below(w, 4),
                            below(w, 4) ? 0 : FILE_READ_ACCESS);
        default:
            return fs_codes[below(w, ARRAYSIZE(fs_codes))];
    }
}

static NTSTATUS send_fs_control(request* r) {
    worker* w = r->w;
    uint8_t* in;

    r->code = choose_fs_code(w);
    in = choose_buffer(w, r->in);

    // Only request oplocks and don't acknowledge any, as some of these crash
    // FsRtlpAcknowledgeOplockBreakByCacheFlags in Windows. This happens with NTFS as well.
    if (r->code == FSCTL_REQUEST_OPLOCK) {
        w->oplock = (REQUEST_OPLOCK_INPUT_BUFFER){
            .StructureVersion = 1,
            .StructureLength = sizeof(w->oplock),
            .RequestedOplockLevel = below(w, 8),
            .Flags = REQUEST_OPLOCK_INPUT_FLAG_REQUEST,
        };

        in = (uint8_t*)&w->oplock;
        r->in = below(w, 4) ? sizeof(w->oplock) : below(w, sizeof(w->oplock));
    }

    note(r, "fsctl");

    return NtFsControlFile(r->h, w->event, NULL, NULL, &w->iosb, r->code, in, r->in, choose_buffer(w, r->out), r->out);
}

static NTSTATUS send_io_control(request* r) {
    worker* w = r->w;

    if (below(w, 4))
        r->code = io_codes[below(w, ARRAYSIZE(io_codes))];
    else
        r->code = CTL_CODE(below(w, 2) ? FILE_DEVICE_UNKNOWN : FILE_DEVICE_DISK, 0x800 * below(w, 2) + below(w, 0x60),
                           below(w, 4), 0);

    note(r, "ioctl");

    return NtDeviceIoControlFile(r->h, w->event, NULL, NULL, &w->iosb, r->code, choose_buffer(w, r->in), r->in,
                                 choose_buffer(w, r->out), r->out);
}

static NTSTATUS query_information(request* r) {
    worker* w = r->w;

    r->code = below(w, 85);

    note(r, "query information");

    return NtQueryInformationFile(r->h, &w->iosb, choose_buffer(w, r->out), r->out, (FILE_INFORMATION_CLASS)r->code);
}

static bool has_name(ULONG class) {
    return class == INFO_RENAME || class == INFO_LINK || class == INFO_RENAME_EX || class == INFO_LINK_EX;
}

// Fills in a FILE_RENAME_INFORMATION or FILE_LINK_INFORMATION that is valid, except perhaps for the
// length of the name.
static uint8_t* make_new_name(worker* w, ULONG* size) {
    FILE_RENAME_INFORMATION* info = (FILE_RENAME_INFORMATION*)w->good;
    ULONG length;
    int count = swprintf(info->FileName, MAX_PATH, L"\\??\\%ls\\%ls", dir, choose_name(w));

    length = (ULONG)count * sizeof(wchar_t);

    memset(info, 0, offsetof(FILE_RENAME_INFORMATION, FileName));

    *(ULONG*)info = below(w, 2) ? 1 : below(w, 0x80); // flags, the lowest of which is "replace"
    info->FileNameLength = below(w, 4) ? length : (ULONG)choose_number(w);
    *size = below(w, 8) ? 24 + length : below(w, 24 + length);

    return w->good;
}

static NTSTATUS set_information(request* r) {
    static const ULONG with_names[] = { INFO_RENAME, INFO_LINK, INFO_RENAME_EX, INFO_LINK_EX };
    worker* w = r->w;
    uint8_t* in;

    if (r->what == THE_FOLDER)
        return NOTHING_SENT;

    r->code = below(w, 4) ? below(w, 85) : with_names[below(w, ARRAYSIZE(with_names))];
    in = has_name(r->code) && below(w, 4) ? make_new_name(w, &r->in) : choose_buffer(w, r->in);
    r->at.QuadPart = in == w->good && r->in >= 8 ? *(LONGLONG*)in : 0;

    note(r, "set information");

    return NtSetInformationFile(r->h, &w->iosb, in, r->in, (FILE_INFORMATION_CLASS)r->code);
}

static NTSTATUS use_volume_information(request* r) {
    worker* w = r->w;

    r->code = below(w, 16);

    note(r, "volume information");

    if (below(w, 4))
        return NtQueryVolumeInformationFile(r->h, &w->iosb, choose_buffer(w, r->out), r->out,
                                            (FS_INFORMATION_CLASS)r->code);

    return NtSetVolumeInformationFile(r->h, &w->iosb, choose_buffer(w, r->in), r->in, (FILE_INFORMATION_CLASS)r->code);
}

static NTSTATUS use_attributes(request* r) {
    worker* w = r->w;
    void* names;

    r->in %= 1024;

    note(r, "EAs");

    if (below(w, 2))
        return NtSetEaFile(r->h, &w->iosb, choose_buffer(w, r->in), r->in);

    names = below(w, 2) ? NULL : choose_buffer(w, r->in);

    return NtQueryEaFile(r->h, &w->iosb, choose_buffer(w, r->out), r->out, below(w, 2), names, r->in,
                         below(w, 2) ? NULL : (ULONG*)w->good, below(w, 2));
}

// These functions don't have a status block and never return STATUS_PENDING.
static NTSTATUS use_security(request* r) {
    worker* w = r->w;
    NTSTATUS status;
    ULONG needed;

    r->code = below(w, 0x200);

    note(r, "security");

    if (below(w, 2) || r->what == THE_FOLDER)
        return NtQuerySecurityObject(r->h, r->code, choose_buffer(w, r->out), r->out, &needed);

    // a real security descriptor with random damage
    status = NtQuerySecurityObject(r->h, 7, w->good, ROOM, &needed);

    if (!NT_SUCCESS(status) || needed == 0 || needed > ROOM)
        return NOTHING_SENT;

    for (ULONG i = below(w, 3); i > 0; i--)
        w->good[below(w, needed)] = (uint8_t)next_random(w);

    return NtSetSecurityObject(r->h, r->code & 7, w->good);
}

static NTSTATUS list_folder(request* r) {
    static wchar_t* const patterns[] = { L"*", L"file?", L"f<", L"", L"no such", L"FILE1", L"\"*>" };
    worker* w = r->w;
    UNICODE_STRING pattern;

    RtlInitUnicodeString(&pattern, patterns[below(w, ARRAYSIZE(patterns))]);

    if (!below(w, 6))
        pattern.Length = (USHORT)next_random(w);

    r->code = 1 + below(w, 85);

    note(r, "list");

    return NtQueryDirectoryFile(r->h, w->event, NULL, NULL, &w->iosb, choose_buffer(w, r->out), r->out, r->code,
                                below(w, 2), below(w, 2) ? NULL : &pattern, below(w, 2));
}

static NTSTATUS watch_folder(request* r) {
    worker* w = r->w;

    r->code = below(w, 0x1000);

    note(r, "notify");

    return NtNotifyChangeDirectoryFile(r->h, w->event, NULL, NULL, &w->iosb, choose_buffer(w, r->out), r->out, r->code,
                                       below(w, 2));
}

static NTSTATUS use_locks(request* r) {
    worker* w = r->w;
    ULONG key = (ULONG)next_random(w);

    note(r, "lock");

    if (below(w, 3))
        return NtLockFile(r->h, w->event, NULL, NULL, &w->iosb, &r->at, &r->length, key, below(w, 2), below(w, 2));

    return NtUnlockFile(r->h, &w->iosb, &r->at, &r->length, key);
}

static NTSTATUS read_data(request* r) {
    worker* w = r->w;

    r->out %= ROOM + 1;

    note(r, "read");

    return NtReadFile(r->h, w->event, NULL, NULL, &w->iosb, choose_buffer(w, r->out), r->out, &r->at, NULL);
}

static NTSTATUS write_data(request* r) {
    worker* w = r->w;

    r->in %= ROOM + 1;

    if (!below(w, 16)) {
        note(r, "flush");

        return NtFlushBuffersFile(r->h, &w->iosb);
    }

    note(r, "write");

    return NtWriteFile(r->h, w->event, NULL, NULL, &w->iosb, choose_buffer(w, r->in), r->in, &r->at, NULL);
}

static NTSTATUS send_any(request* r) {
    uint32_t dice = below(r->w, 24);

    if (dice < 8)
        return send_fs_control(r);

    if (dice < 10)
        return send_io_control(r);

    if (dice < 13)
        return query_information(r);

    if (dice < 16)
        return set_information(r);

    if (dice == 16)
        return use_volume_information(r);

    if (dice == 17)
        return use_attributes(r);

    if (dice == 18)
        return use_security(r);

    if (dice < 21 && r->what != A_FILE)
        return below(r->w, 4) ? list_folder(r) : watch_folder(r);

    if (dice == 21)
        return use_locks(r);

    if (dice == 22)
        return read_data(r);

    return write_data(r);
}

void send_request(worker* w, HANDLE h, target what) {
    request r = {
        .w = w,
        .h = h,
        .what = what,
        .in = choose_size(w),
        .out = choose_size(w),
        .at.QuadPart = (LONGLONG)choose_number(w),
        .length.QuadPart = (LONGLONG)choose_number(w),
    };

    NTSTATUS status;

    w->iosb.Status = STATUS_PENDING;

    ResetEvent(w->event);

    status = send_any(&r);

    if (status == STATUS_PENDING) {
        if (WaitForSingleObject(w->event, below(w, 20)) == WAIT_TIMEOUT) {
            IO_STATUS_BLOCK iosb;

            NtCancelIoFile(h, &iosb); // this waits until the request has ended
            WaitForSingleObject(w->event, INFINITE);
        }

        status = w->iosb.Status;
    }

    if (NT_SUCCESS(status))
        w->fine++;
}
