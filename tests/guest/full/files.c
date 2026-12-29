// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// The files of the threads, which get written until the disk is full, checked and deleted.

#include "full.h"

static const char* const kind_names[] = { "cached", "unbuffered", "preallocated", "mapped" };

static uint64_t next_random(writer* w) {
    w->random ^= w->random << 13;
    w->random ^= w->random >> 7;
    w->random ^= w->random << 17;

    return w->random;
}

static void make_path(wchar_t* path, const writer* w, uint64_t id) {
    swprintf(path, MAX_PATH, L"%ls\\w%d\\%llu", directory, w->number, id);
}

void init_writer(writer* w, int number, uint64_t seed) {
    wchar_t path[MAX_PATH];

    w->number = number;
    w->random = (seed + 1) * 0x9E3779B97F4A7C15ull ^ (uint64_t)(number + 1) << 40;
    w->buf = VirtualAlloc(NULL, BUFFER, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    w->back = VirtualAlloc(NULL, BUFFER, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    if (!w->buf || !w->back)
        fail("allocating memory: error %lu", GetLastError());

    swprintf(path, MAX_PATH, L"%ls\\w%d", directory, number);

    if (!CreateDirectoryW(path, NULL) && GetLastError() != ERROR_ALREADY_EXISTS)
        fail("creating a directory: error %lu", GetLastError());
}

static uint64_t choose_size(writer* w) {
    switch (next_random(w) % 5) {
        case 0:
            return next_random(w) % 900; // small enough to be stored in the metadata, if the filesystem does this
        case 1:
            return next_random(w) % 40000;
        case 2:
            return next_random(w) % (1 << 20);
        default:
            return next_random(w) % (12 << 20);
    }
}

static bool preallocate(HANDLE h, uint64_t size) {
    FILE_ALLOCATION_INFO allocation = { .AllocationSize.QuadPart = (LONGLONG)size };

    return SetFileInformationByHandle(h, FileAllocationInfo, &allocation, sizeof(allocation));
}

// Writes the file using a view and returns the error. Creating the mapping extends the file, so
// this has to fail if there isn't enough space.
static DWORD write_mapped(HANDLE h, file* f, uint64_t size) {
    HANDLE mapping = CreateFileMappingW(h, NULL, PAGE_READWRITE, (DWORD)(size >> 32), (DWORD)size, NULL);
    uint8_t* view;
    DWORD error;

    if (!mapping)
        return GetLastError();

    view = MapViewOfFile(mapping, FILE_MAP_WRITE, 0, 0, 0);
    error = GetLastError();

    CloseHandle(mapping);

    if (!view)
        return error;

    make_content(view, f->id, 0, size);

    f->size = size;

    if (!FlushViewOfFile(view, 0))
        fail("flushing a mapped view of %llu bytes, which the file had been made long enough for: error %lu", size,
             GetLastError());

    UnmapViewOfFile(view);

    return 0;
}

// Writes the file in several pieces and returns the error.
static DWORD write_pieces(writer* w, HANDLE h, file* f, uint64_t size) {
    while (f->size < size) {
        uint64_t piece = 1 + next_random(w) % BUFFER;
        DWORD done = 0;

        if (f->kind == UNBUFFERED)
            piece = round_up(piece);

        piece = min(piece, size - f->size);

        make_content(w->buf, f->id, f->size, piece);

        if (!WriteFile(h, w->buf, (DWORD)piece, &done, NULL))
            return GetLastError();

        f->size += done;

        if (done != piece) // it wrote as much as there was space for
            return ERROR_DISK_FULL;
    }

    return 0;
}

// Truncates the file, in case a call that failed has extended it.
static void cut_to_accepted(HANDLE h, const file* f) {
    FILE_END_OF_FILE_INFO end = { .EndOfFile.QuadPart = (LONGLONG)f->size };

    if (!SetFileInformationByHandle(h, FileEndOfFileInfo, &end, sizeof(end)))
        fail("cutting a %s file to the %llu bytes accepted: error %lu", kind_names[f->kind], f->size, GetLastError());
}

// Writes the file and returns the error. f->size is set to the amount that was accepted.
static DWORD write_file(writer* w, HANDLE h, file* f) {
    uint64_t size = choose_size(w);
    DWORD error = 0;

    if (f->kind == UNBUFFERED)
        size = round_up(size);

    if (f->kind == MAPPED && size)
        error = write_mapped(h, f, size);
    else if (f->kind == PREALLOCATED && size && !preallocate(h, size))
        error = GetLastError();
    else
        error = write_pieces(w, h, f, size);

    if (error && !is_disk_full(error))
        fail("writing a %s file at %llu: error %lu", kind_names[f->kind], f->size, error);

    if (error)
        cut_to_accepted(h, f);

    if ((error || next_random(w) % 2) && !FlushFileBuffers(h))
        fail("flushing a %s file of %llu bytes, all accepted: error %lu", kind_names[f->kind], f->size, GetLastError());

    return error;
}

DWORD WINAPI fill_disk(void* p) {
    writer* w = p;
    int refused = 0;

    w->written = 0;

    while (refused < 3 && w->count < MAX_FILES && !failed) {
        file* f = &w->files[w->count];
        wchar_t path[MAX_PATH];
        HANDLE h;

        *f = (file){
            .id = (uint64_t)w->number << 32 | (uint32_t)next_random(w),
            .kind = (file_kind)(next_random(w) % KIND_COUNT),
        };

        make_path(path, w, f->id);

        h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_NEW,
                        f->kind == UNBUFFERED ? FILE_FLAG_NO_BUFFERING : 0, NULL);

        if (h == INVALID_HANDLE_VALUE) {
            if (!is_disk_full(GetLastError()))
                fail("creating a file: error %lu", GetLastError());

            refused++;

            continue;
        }

        if (write_file(w, h, f))
            refused++;

        w->count++;
        w->written += f->size;

        CloseHandle(h);
    }

    return 0;
}

static void check_content(writer* w, HANDLE h, const file* f) {
    for (uint64_t offset = 0; offset < f->size;) {
        DWORD got = 0, same = 0;

        if (!ReadFile(h, w->back, BUFFER, &got, NULL) || !got) {
            fail("reading a %s file at %llu of %llu: error %lu", kind_names[f->kind], offset, f->size, GetLastError());

            return;
        }

        make_content(w->buf, f->id, offset, got);

        while (same < got && w->buf[same] == w->back[same])
            same++;

        offset += same;

        if (same == got)
            continue;

        fail("a %s file of %llu bytes reads back wrong from %llu on", kind_names[f->kind], f->size, offset);

        return;
    }
}

static void check_file(writer* w, const file* f) {
    LARGE_INTEGER size = { 0 };
    wchar_t path[MAX_PATH];
    HANDLE h;

    make_path(path, w, f->id);

    h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, FILE_FLAG_SEQUENTIAL_SCAN, NULL);

    if (h == INVALID_HANDLE_VALUE) {
        fail("opening a %s file: error %lu", kind_names[f->kind], GetLastError());

        return;
    }

    if (!GetFileSizeEx(h, &size) || (uint64_t)size.QuadPart != f->size)
        fail("a %s file has %lld bytes, not %llu", kind_names[f->kind], size.QuadPart, f->size);
    else
        check_content(w, h, f);

    CloseHandle(h);
}

DWORD WINAPI check_files(void* p) {
    writer* w = p;

    for (int i = 0; i < w->count && !failed; i++)
        check_file(w, &w->files[i]);

    return 0;
}

static void rename_and_back(const wchar_t* path) {
    wchar_t new_path[MAX_PATH];

    swprintf(new_path, MAX_PATH, L"%ls.new", path);

    if (!MoveFileExW(path, new_path, 0) || !MoveFileExW(new_path, path, 0))
        fail("renaming a file: error %lu", GetLastError());
}

// Checks the files, then deletes half of them and renames some.
DWORD WINAPI check_and_delete(void* p) {
    writer* w = p;
    int kept = 0;

    check_files(w);

    for (int i = 0; i < w->count && !failed; i++) {
        wchar_t path[MAX_PATH];

        make_path(path, w, w->files[i].id);

        if (next_random(w) % 4 == 0)
            rename_and_back(path);

        if (next_random(w) % 2)
            w->files[kept++] = w->files[i];
        else if (!DeleteFileW(path))
            fail("deleting a file: error %lu", GetLastError());
    }

    w->count = kept;

    return 0;
}
