// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for files that are mapped.

#include "habits.h"

#define PAGES 32
#define PAGE 4096

static volatile char* map_file(HANDLE h, HANDLE* map) {
    volatile char* view;

    *map = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL);
    view = *map ? MapViewOfFile(*map, FILE_MAP_WRITE, 0, 0, 0) : NULL;

    if (!view)
        report("mapping the file: error %lu", GetLastError());

    return view;
}

// Does an unbuffered write to a file while somebody else has it mapped. Opening it like that and
// then mapping it has to show the new data.
void check_unbuffered_write_to_a_mapped_file(void) {
    char* page = VirtualAlloc(NULL, PAGE, MEM_RESERVE | MEM_COMMIT, PAGE_READWRITE);
    HANDLE h = open_file(L"mapped too", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0), map;
    volatile char* view;

    fill_pages(h, PAGES, 'a');
    CloseHandle(h);

    h = open_file(L"mapped too", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING);
    view = map_file(h, &map);

    if (!view)
        return;

    for (unsigned i = 0; i < PAGES; i++)
        view[i * PAGE] = 'b';

    memset(page, 'c', PAGE);
    write_at(h, 8 * PAGE, page, PAGE);

    // this changes the end of the file while it's mapped
    write_at(h, PAGES * PAGE, page, PAGE);

    UnmapViewOfFile((const void*)view);
    CloseHandle(map);
    CloseHandle(h);

    h = open_file(L"mapped too", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING);
    view = map_file(h, &map);

    if (!view)
        return;

    if (view[7 * PAGE] != 'b' || view[9 * PAGE] != 'b')
        report("what was written through the view is gone");

    if (view[8 * PAGE] != 'c' || view[8 * PAGE + 1] != 'c' || view[PAGES * PAGE] != 'c')
        report("the view shows the old data: %02x %02x %02x", view[8 * PAGE], view[8 * PAGE + 1], view[PAGES * PAGE]);

    if (!ReadFile(h, page, PAGE, &(DWORD){ 0 }, NULL) || page[0] != 'b' || page[1] != 'a')
        report("an unbuffered read gets other data than the view");

    UnmapViewOfFile((const void*)view);
    CloseHandle(map);
    CloseHandle(h);
    VirtualFree(page, 0, MEM_RELEASE);
}

static void* map_and_close(const wchar_t* name, DWORD access, DWORD protection, DWORD how) {
    HANDLE h = open_file(name, access, SHARE_ALL, OPEN_EXISTING, 0);
    HANDLE section = CreateFileMappingW(h, NULL, protection, 0, 0, NULL);
    void* view = section ? MapViewOfFile(section, how, 0, 0, 0) : NULL;

    if (!view)
        report("mapping %ls: error %lu", name, GetLastError());

    CloseHandle(section);
    CloseHandle(h);

    return view;
}

static DWORD open_without_writers(const wchar_t* name) {
    HANDLE h = CreateFileW(get_path(name), GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
    DWORD error = h == INVALID_HANDLE_VALUE ? GetLastError() : 0;

    if (!error)
        CloseHandle(h);

    return error;
}

// A backup program opens a file in a way that nobody can write to it. The previous handles have
// been closed, but there's still a view.
void check_sharing_with_who_has_it_mapped(void) {
    void* view;
    DWORD error;

    make_file(L"written through a view", "text");
    make_file(L"read through a view", "text");

    view = map_and_close(L"written through a view", GENERIC_READ | GENERIC_WRITE, PAGE_READWRITE, FILE_MAP_WRITE);
    error = open_without_writers(L"written through a view");

    if (error != ERROR_SHARING_VIOLATION)
        report("opened without writers while one can write to it: error %lu", error);

    CloseHandle(open_file(L"written through a view", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0));

    if (view)
        UnmapViewOfFile(view);

    view = map_and_close(L"read through a view", GENERIC_READ, PAGE_READONLY, FILE_MAP_READ);
    error = open_without_writers(L"read through a view");

    if (error)
        report("opened without writers while one reads it: error %lu", error);

    if (view)
        UnmapViewOfFile(view);
}
