// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for when the times of files change.

#include "habits.h"

// If a write doesn't change the size, the file's time still changes immediately rather than when
// the cache gets written.
void check_time_of_a_write(void) {
    LONGLONG before;
    HANDLE h;

    make_file(L"time1", "0123456789");

    h = open_file(L"time1", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    write_at(h, 0, "a", 1);

    before = get_write_time(h);

    Sleep(300);
    write_at(h, 2, "b", 1);

    if (get_write_time(h) == before)
        report("the write time is the same after a write");

    CloseHandle(h);

    if (get_write_time_of(L"time1") == before)
        report("the write time is the same after the file was closed");
}

// After that it has to stay the same when the cache is written to disk later.
void check_time_after_the_cache(void) {
    LONGLONG t, last, later;
    HANDLE h;

    make_file(L"time2", "0123456789");
    Sleep(1500);

    h = open_file(L"time2", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    write_at(h, 0, "a", 1);
    write_at(h, 2, "b", 1);

    last = get_time();

    CloseHandle(h);

    t = get_write_time_of(L"time2");

    Sleep(8000);

    later = get_write_time_of(L"time2");

    if (later != t)
        report("the write time moved by %lld ms while nobody wrote", (later - t) / 10000);

    if (later > last + SECOND || later < last - SECOND)
        report("the write time is %lld ms from the last write", (later - last) / 10000);
}

// If a program that extracts or copies files sets a time, the file keeps it, whichever handle was
// used for this.
void check_time_given_by_another_handle(void) {
    FILETIME given = { .dwLowDateTime = 0x12340000, .dwHighDateTime = 0x01D00000 };
    LONGLONG want = ((LONGLONG)given.dwHighDateTime << 32) | given.dwLowDateTime, got;
    HANDLE h, h2;

    make_file(L"time3", "0123456789");

    h = open_file(L"time3", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    write_at(h, 0, "a", 1);
    write_at(h, 2, "b", 1);
    CloseHandle(h);

    h2 = open_file(L"time3", FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

    if (!SetFileTime(h2, NULL, NULL, &given))
        report("SetFileTime: error %lu", GetLastError());

    CloseHandle(h2);
    Sleep(8000);

    got = get_write_time_of(L"time3");

    if (llabs(got - want) > 2 * SECOND)
        report("the file's time is %lld s from the one it was given", (got - want) / SECOND);
}

// The same with both handles open at the same time, and caching started by a third one.
void check_time_given_while_open(void) {
    FILETIME given = { .dwLowDateTime = 0x12340000, .dwHighDateTime = 0x01D00000 };
    LONGLONG want = ((LONGLONG)given.dwHighDateTime << 32) | given.dwLowDateTime, got;
    HANDLE reader, h, h2;
    char c;
    DWORD n;

    make_file(L"time4", "0123456789");

    reader = open_file(L"time4", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    ReadFile(reader, &c, 1, &n, NULL);

    h = open_file(L"time4", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    write_at(h, 0, "a", 1);
    write_at(h, 2, "b", 1);

    h2 = open_file(L"time4", FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

    if (!SetFileTime(h2, NULL, NULL, &given))
        report("SetFileTime: error %lu", GetLastError());

    CloseHandle(h2);
    Sleep(8000);

    got = get_write_time(reader);

    if (llabs(got - want) > 2 * SECOND)
        report("the file's time is %lld s from the one it was given, with the writer's handle open",
               (got - want) / SECOND);

    CloseHandle(h);
    CloseHandle(reader);

    got = get_write_time_of(L"time4");

    if (llabs(got - want) > 2 * SECOND)
        report("the file's time is %lld s from the one it was given, after the writer closed the file",
               (got - want) / SECOND);
}

// For a file that stays open long after its last write, such as a log, the time is that of the
// write rather than when it was closed.
void check_time_of_a_long_open_file(void) {
    LONGLONG last, got;
    HANDLE h;

    make_file(L"time5", "0123456789");

    h = open_file(L"time5", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    write_at(h, 0, "a", 1);
    write_at(h, 2, "b", 1);

    last = get_time();

    Sleep(6000);
    CloseHandle(h);

    got = get_write_time_of(L"time5");

    if (llabs(got - last) > SECOND)
        report("the write time is %lld ms from the last write", (got - last) / 10000);
}

// If something is done now, its time is neither in the future nor before it was done, according to
// the clock used by programs.
void check_times_by_the_clock(void) {
    static const char* const names[] = { "creation", "access", "write", "change" };

    for (int i = 0; i < 300; i++) {
        FILE_BASIC_INFO b = { 0 };
        FILETIME before, after;
        LONGLONG from, to;
        HANDLE h;

        DeleteFileW(get_path(L"time6"));
        GetSystemTimeAsFileTime(&before);

        h = open_file(L"time6", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_NEW, 0);

        write_at(h, 0, "a", 1);

        if (!GetFileInformationByHandleEx(h, FileBasicInfo, &b, sizeof(b)))
            report("asking for the times: error %lu", GetLastError());

        GetSystemTimeAsFileTime(&after);
        CloseHandle(h);

        from = ((LONGLONG)before.dwHighDateTime << 32) | before.dwLowDateTime;
        to = ((LONGLONG)after.dwHighDateTime << 32) | after.dwLowDateTime;
        LONGLONG times[] = { b.CreationTime.QuadPart, b.LastAccessTime.QuadPart, b.LastWriteTime.QuadPart,
                             b.ChangeTime.QuadPart };

        for (int k = 0; k < 4; k++)
            if (times[k] < from || times[k] > to) {
                report("file %d: the %s time is %lld us %s", i, names[k],
                       (times[k] > to ? times[k] - to : from - times[k]) / 10,
                       times[k] > to ? "ahead of the clock" : "before the file was made");

                return;
            }
    }
}

#define STREAM_FILES 60
#define STREAM_SIZE 3000 // ext4 only has space for one block

static void make_with_stream(const wchar_t* name, const wchar_t* stream, DWORD stream_size, LONGLONG write_time) {
    static const char data[STREAM_SIZE];
    FILE_BASIC_INFO info = { .LastWriteTime.QuadPart = write_time };
    HANDLE h;

    make_file(name, "file");

    h = open_file(stream, GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    write_at(h, 0, data, stream_size);
    CloseHandle(h);

    h = open_file(name, FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

    if (!SetFileInformationByHandle(h, FileBasicInfo, &info, sizeof(info)))
        report("setting the time: error %lu", GetLastError());

    CloseHandle(h);
}

// The cache writes streams later on, and tells the filesystem their sizes at that point. Neither
// counts as a change to the file.
void check_time_after_a_stream(void) {
    LONGLONG then = get_time() - 1000 * SECOND;
    unsigned times = 0, sizes = 0;
    wchar_t name[32], stream[32];

    for (unsigned i = 0; i < STREAM_FILES; i++) {
        swprintf(name, 32, L"after%u", i);
        swprintf(stream, 32, L"after%u:stream", i);
        make_with_stream(name, stream, STREAM_SIZE - i, then + i);
    }

    Sleep(8000);

    for (unsigned i = 0; i < STREAM_FILES; i++) {
        LARGE_INTEGER size;
        HANDLE h;

        swprintf(name, 32, L"after%u", i);
        swprintf(stream, 32, L"after%u:stream", i);

        times += get_write_time_of(name) / 10000 != (then + i) / 10000; // compare in ms
        h = open_file(stream, GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
        sizes += !GetFileSizeEx(h, &size) || size.QuadPart != STREAM_SIZE - i;

        CloseHandle(h);
        DeleteFileW(get_path(name)); // the host wouldn't know what to compare the streams with
    }

    if (times || sizes)
        report("seconds after a stream was written, %u of %u files have another write time than was set, "
               "%u streams another size", times, STREAM_FILES, sizes);
}
