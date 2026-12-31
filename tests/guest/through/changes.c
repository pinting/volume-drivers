// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// The changes, and how to check whether each has been done.

#include "through.h"
#include <winioctl.h>

#define SOME_TIME 131000000000000000LL // in 2016

static void create(const wchar_t* name, uint32_t size, DWORD flags, bool flush) {
    HANDLE h = open_file(name, GENERIC_WRITE, CREATE_NEW, flags);

    if (size)
        write_version(h, name, 1, 0, size);

    if (flush && !FlushFileBuffers(h))
        fail("FlushFileBuffers");

    CloseHandle(h);
}

static state look_created(const wchar_t* name, uint32_t size) {
    if (!exists(name))
        return NOT_DONE;

    return holds(name, name, 1, size, 0, 0) ? DONE : DAMAGED;
}

static state look_changed(const wchar_t* name, bool done) {
    if (done)
        return DONE;

    return holds(name, name, 0, OLD_SIZE, 0, 0) ? NOT_DONE : DAMAGED;
}

static void make_flush(void) {
    create(L"flush", 300000, 0, true);
}

static state look_flush(void) {
    return look_created(L"flush", 300000);
}

static void make_create(void) {
    create(L"create", 300000, FILE_FLAG_WRITE_THROUGH, false);
}

static state look_create(void) {
    return look_created(L"create", 300000);
}

static void make_direct(void) {
    create(L"direct", 262144, FILE_FLAG_WRITE_THROUGH | FILE_FLAG_NO_BUFFERING, false);
}

static state look_direct(void) {
    return look_created(L"direct", 262144);
}

static void make_overwrite(void) {
    HANDLE h = open_file(L"overwrite", GENERIC_WRITE, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH);

    write_version(h, L"overwrite", 1, 4000, 100000);
    CloseHandle(h);
}

static state look_overwrite(void) {
    return look_changed(L"overwrite", holds(L"overwrite", L"overwrite", 0, OLD_SIZE, 4000, 104000));
}

// Only changes the data, so that it can't accidentally reach the disk as part of a metadata commit.
static void make_in_place(void) {
    HANDLE h = open_file(L"in_place", GENERIC_WRITE, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH | FILE_FLAG_NO_BUFFERING);

    write_version(h, L"in_place", 1, 8192, 65536);
    CloseHandle(h);
}

static state look_in_place(void) {
    return look_changed(L"in_place", holds(L"in_place", L"in_place", 0, OLD_SIZE, 8192, 8192 + 65536));
}

static void zero(const wchar_t* name, uint32_t start, uint32_t end) {
    HANDLE h = open_file(name, GENERIC_WRITE, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH);
    FILE_ZERO_DATA_INFORMATION range = { .FileOffset.QuadPart = start, .BeyondFinalZero.QuadPart = end };
    DWORD done;

    if (!DeviceIoControl(h, FSCTL_SET_ZERO_DATA, &range, sizeof(range), NULL, 0, &done, NULL))
        fail("FSCTL_SET_ZERO_DATA");

    CloseHandle(h);
}

static void make_zero(void) {
    zero(L"zero", 4000, 104000);
}

static state look_zero(void) {
    return look_changed(L"zero", holds(L"zero", L"zero", 0, OLD_SIZE, 4000, 104000));
}

// This is inside of a block, so that only data changes.
static void make_zero_part(void) {
    zero(L"zero_part", 5000, 5500);
}

static state look_zero_part(void) {
    return look_changed(L"zero_part", holds(L"zero_part", L"zero_part", 0, OLD_SIZE, 5000, 5500));
}

static void make_append(void) {
    HANDLE h = open_file(L"append", GENERIC_WRITE, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH);

    write_version(h, L"append", 0, OLD_SIZE, 777);
    CloseHandle(h);
}

static state look_append(void) {
    return look_changed(L"append", holds(L"append", L"append", 0, OLD_SIZE + 777, 0, 0));
}

static void make_truncate(void) {
    HANDLE h = open_file(L"truncate", GENERIC_WRITE, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH);

    if (SetFilePointer(h, 5000, NULL, FILE_BEGIN) != 5000 || !SetEndOfFile(h))
        fail("SetEndOfFile");

    CloseHandle(h);
}

static state look_truncate(void) {
    return look_changed(L"truncate", holds(L"truncate", L"truncate", 0, 5000, 0, 0));
}

static void make_rename(void) {
    if (!MoveFileExW(get_path(L"rename"), get_path(L"renamed"), MOVEFILE_WRITE_THROUGH))
        fail("MoveFileEx");
}

static state look_rename(void) {
    if (!exists(L"renamed"))
        return look_changed(L"rename", false);

    return !exists(L"rename") && holds(L"renamed", L"rename", 0, OLD_SIZE, 0, 0) ? DONE : DAMAGED;
}

static void make_replace(void) {
    if (!MoveFileExW(get_path(L"tmp"), get_path(L"replace"), MOVEFILE_WRITE_THROUGH | MOVEFILE_REPLACE_EXISTING))
        fail("MoveFileEx");
}

static state look_replace(void) {
    if (!exists(L"tmp"))
        return holds(L"replace", L"tmp", 0, OLD_SIZE, 0, 0) ? DONE : DAMAGED;

    if (look_changed(L"tmp", false) == DAMAGED)
        return DAMAGED;

    return look_changed(L"replace", false);
}

// Saves a file like many programs do, without waiting for the disk. Flushing another file can then write the
// metadata of this one, and that mustn't replace the old file with one that has no data yet.
static void make_save(void) {
    HANDLE h = open_file(L"save.new", GENERIC_WRITE, CREATE_NEW, 0);

    write_version(h, L"save", 1, 0, OLD_SIZE);
    CloseHandle(h);

    if (!MoveFileExW(get_path(L"save.new"), get_path(L"save"), MOVEFILE_REPLACE_EXISTING))
        fail("MoveFileEx");

    create(L"other", 10, 0, true);
}

static state look_save(void) {
    return look_changed(L"save", holds(L"save", L"save", 1, OLD_SIZE, 0, 0));
}

static void make_delete(void) {
    HANDLE h = open_file(L"delete", DELETE, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH);
    FILE_DISPOSITION_INFO info = { .DeleteFile = TRUE };

    if (!SetFileInformationByHandle(h, FileDispositionInfo, &info, sizeof(info)))
        fail("deleting");

    CloseHandle(h);
}

static state look_delete(void) {
    return look_changed(L"delete", !exists(L"delete"));
}

static void make_time(void) {
    HANDLE h = open_file(L"time", FILE_WRITE_ATTRIBUTES, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH);
    FILE_BASIC_INFO info = { .LastWriteTime.QuadPart = SOME_TIME };

    if (!SetFileInformationByHandle(h, FileBasicInfo, &info, sizeof(info)))
        fail("setting the time");

    CloseHandle(h);
}

static state look_time(void) {
    WIN32_FILE_ATTRIBUTE_DATA data = { 0 };
    ULARGE_INTEGER time;

    GetFileAttributesExW(get_path(L"time"), GetFileExInfoStandard, &data);

    time.LowPart = data.ftLastWriteTime.dwLowDateTime;
    time.HighPart = data.ftLastWriteTime.dwHighDateTime;

    return look_changed(L"time", time.QuadPart == SOME_TIME && holds(L"time", L"time", 0, OLD_SIZE, 0, 0));
}

static void make_empty(void) {
    create(L"empty", 0, FILE_FLAG_WRITE_THROUGH, false);
}

static state look_empty(void) {
    return look_created(L"empty", 0);
}

const change changes[] = {
    { L"flush", make_flush, look_flush },
    { L"create", make_create, look_create },
    { L"direct", make_direct, look_direct },
    { L"overwrite", make_overwrite, look_overwrite },
    { L"in_place", make_in_place, look_in_place },
    { L"zero", make_zero, look_zero },
    { L"zero_part", make_zero_part, look_zero_part },
    { L"append", make_append, look_append },
    { L"truncate", make_truncate, look_truncate },
    { L"rename", make_rename, look_rename },
    { L"replace", make_replace, look_replace },
    { L"save", make_save, look_save },
    { L"delete", make_delete, look_delete },
    { L"time", make_time, look_time },
    { L"empty", make_empty, look_empty },
};
const size_t change_count = ARRAYSIZE(changes);
