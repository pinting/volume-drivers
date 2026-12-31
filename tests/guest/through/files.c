// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// The files and their contents, which are version 0 before the change and version 1 after it. Version 1 of
// those that get zeroed consists of zeroes.

#include "through.h"

static const wchar_t* folder;

void set_folder(const wchar_t* path) {
    folder = path;
}

const wchar_t* get_path(const wchar_t* name) {
    static wchar_t paths[4][MAX_PATH];
    static int next;
    wchar_t* path = paths[next++ % 4];

    _snwprintf(path, MAX_PATH, L"%ls\\%ls", folder, name);

    path[MAX_PATH - 1] = 0;

    return path;
}

void fail(const char* what) {
    printf("FAIL %s: error %lu\n", what, GetLastError());
    exit(1);
}

// aligned for unbuffered writes
static uint8_t* get_buffer(void) {
    static uint8_t* buffer;

    if (!buffer)
        buffer = VirtualAlloc(NULL, BUFFER_SIZE, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    if (!buffer)
        fail("VirtualAlloc");

    return buffer;
}

static uint8_t get_byte(const wchar_t* name, int version, uint32_t offset) {
    if (version == 1 && !wcsncmp(name, L"zero", 4))
        return 0;

    return (uint8_t)((offset * 2654435761u >> 13) + name[0] * 31 + name[1] * 7 + version * 101);
}

HANDLE open_file(const wchar_t* name, DWORD access, DWORD disposition, DWORD flags) {
    HANDLE h = CreateFileW(get_path(name), access, FILE_SHARE_READ, NULL, disposition, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        fail("opening a file");

    return h;
}

void write_version(HANDLE h, const wchar_t* name, int version, uint32_t offset, uint32_t size) {
    LARGE_INTEGER position = { .QuadPart = offset };
    uint8_t* buffer = get_buffer();
    DWORD done;

    for (uint32_t i = 0; i < size; i++)
        buffer[i] = get_byte(name, version, offset + i);

    if (!SetFilePointerEx(h, position, NULL, FILE_BEGIN) || !WriteFile(h, buffer, size, &done, NULL) || done != size)
        fail("writing");
}

bool exists(const wchar_t* name) {
    return GetFileAttributesW(get_path(name)) != INVALID_FILE_ATTRIBUTES;
}

// Whether path has the contents of the file called name, i.e. size bytes of the given version,
// except that the range from start to end is version 1.
bool holds(const wchar_t* path, const wchar_t* name, int version, uint32_t size, uint32_t start, uint32_t end) {
    HANDLE h = CreateFileW(get_path(path), GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
    uint8_t* buffer = get_buffer();
    DWORD done = 0;
    bool same;

    if (h == INVALID_HANDLE_VALUE)
        return false;

    same = ReadFile(h, buffer, BUFFER_SIZE, &done, NULL) && done == size;

    for (uint32_t i = 0; same && i < size; i++)
        same = buffer[i] == get_byte(name, i >= start && i < end ? 1 : version, i);

    CloseHandle(h);

    return same;
}
