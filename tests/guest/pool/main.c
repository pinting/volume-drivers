// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks whether requests leak kernel memory, for test F44.
//
//     pool <directory> <times> [word]     (word: only run the checks with this in their name)
//
// This does each type of request many times, including those that fail, and compares the number of
// allocations for each pool tag before and after. If a filesystem keeps something for a while, i.e.
// a cache, it doesn't grow with each request. If the number grows by about one per request, three
// times in a row, it's a leak.
//
// Prints "LEAK <request>: <tag> <how many> in <times>, <bytes> bytes", and POOL_DONE at the end.

#include "pool.h"

#define REQUEST(f) { #f, f }

static const struct {
    const char* name;
    request_fn run;
} requests[] = {
    REQUEST(open_close), REQUEST(open_root), REQUEST(open_missing), REQUEST(open_missing_folder),
    REQUEST(open_below_file), REQUEST(open_bad_name), REQUEST(open_long_name), REQUEST(create_existing),
    REQUEST(create_folder_existing), REQUEST(open_folder_as_file), REQUEST(open_hidden_wrongly),
    REQUEST(open_readonly), REQUEST(violate_sharing), REQUEST(overwrite), REQUEST(create_delete),
    REQUEST(delete_on_close), REQUEST(create_folder), REQUEST(delete_full_folder), REQUEST(write_small),
    REQUEST(write_large), REQUEST(write_flushed), REQUEST(use_unbuffered), REQUEST(read_small),
    REQUEST(read_overlapped), REQUEST(read_from_disk), REQUEST(resize), REQUEST(allocate), REQUEST(map), REQUEST(rename_there_and_back),
    REQUEST(rename_across), REQUEST(rename_folder), REQUEST(rename_onto), REQUEST(rename_below_itself),
    REQUEST(rename_replacing), REQUEST(replace_file), REQUEST(rename_posix), REQUEST(delete_posix),
    REQUEST(link_unlink), REQUEST(link_existing), REQUEST(list_link_names), REQUEST(write_stream),
    REQUEST(delete_stream), REQUEST(open_missing_stream), REQUEST(list_streams), REQUEST(list_all),
    REQUEST(list_some), REQUEST(list_none), REQUEST(list_classes), REQUEST(query_all), REQUEST(query_folder),
    REQUEST(query_volume), REQUEST(set_wrongly), REQUEST(set_times), REQUEST(set_attributes), REQUEST(set_security),
    REQUEST(use_eas), REQUEST(open_by_id), REQUEST(use_reparse_points), REQUEST(use_symlink),
    REQUEST(open_through_link), REQUEST(lock_bytes), REQUEST(request_oplock), REQUEST(watch_folder),
    REQUEST(send_controls), REQUEST(use_sparse_file), REQUEST(get_object_id), REQUEST(compress), REQUEST(clone),
    REQUEST(use_volume), REQUEST(flush_volume),
};

wchar_t dir[MAX_PATH];
wchar_t volume[8];
char buf[65536];

const wchar_t* get_path(const wchar_t* name) {
    static wchar_t names[4][MAX_PATH];
    static int n;
    wchar_t* path = names[n++ % 4];

    swprintf(path, MAX_PATH, L"%ls\\%ls", dir, name);

    return path;
}

HANDLE open_file(const wchar_t* name, DWORD access, DWORD share, DWORD disposition, DWORD flags) {
    return CreateFileW(get_path(name), access, share, NULL, disposition, flags, NULL);
}

HANDLE open_rw(const wchar_t* name) {
    return open_file(name, GENERIC_READ | GENERIC_WRITE | DELETE, SHARE_ALL, OPEN_ALWAYS, 0);
}

void close(HANDLE h) {
    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);
}

static void make_file(const wchar_t* name) {
    HANDLE h = open_rw(name);
    DWORD done;

    WriteFile(h, buf, 3000, &done, NULL);
    close(h);
}

// Creates the file for read_from_disk. It has an odd number of stripes. With an even number,
// alternating between the copies of a RAID10 would coincide with the stripes, and half of the disks
// would never be read.
static void make_file_on_disk(void) {
    HANDLE h = open_rw(L"on disk");
    static char b[sizeof(buf)];
    DWORD done;

    for (int i = 0; i < ON_DISK_PIECES; i++) {
        memset(b, 'a' + i, sizeof(b));

        if (!WriteFile(h, b, sizeof(b), &done, NULL) || done != sizeof(b))
            fail("writing", i);
    }

    if (!FlushFileBuffers(h))
        fail("flushing", 0);

    close(h);
}

// Reports a request that should have succeeded, but not hundreds of times.
void fail(const char* what, int where) {
    static int n;

    if (n++ < 10)
        printf("POOL_FAILED %s %d: error %lu\n", what, where, GetLastError());
}

static void prepare(void) {
    CreateDirectoryW(dir, NULL);
    CreateDirectoryW(get_path(L"folder"), NULL);
    close(open_rw(L"folder\\in folder"));
    close(open_rw(L"readonly"));
    SetFileAttributesW(get_path(L"readonly"), FILE_ATTRIBUTE_READONLY);
    close(open_rw(L"hidden"));
    SetFileAttributesW(get_path(L"hidden"), FILE_ATTRIBUTE_HIDDEN | FILE_ATTRIBUTE_SYSTEM);
    CreateSymbolicLinkW(get_path(L"to folder"), L"folder", SYMBOLIC_LINK_FLAG_DIRECTORY);
    make_file(L"a");
    make_file_on_disk();

    for (wchar_t c = L'b'; c <= L'z'; c++) {
        wchar_t name[32];

        swprintf(name, 32, L"%lc some file", c);
        make_file(name);
    }
}

// Removes what the harness doesn't compare. This is streams and links to directories, as on ext4 a
// link is a file and doesn't say what it's for.
static void clean_up(void) {
    if (!RemoveDirectoryW(get_path(L"to folder")))
        DeleteFileW(get_path(L"to folder"));

    DeleteFileW(get_path(L"a:stream"));
}

int wmain(int argc, wchar_t** argv) {
    int times = argc > 2 ? _wtoi(argv[2]) : 0;
    char word[64] = "";

    if (times <= 0) {
        printf("usage: pool <directory> <times> [word]\n");

        return 2;
    }

    if (argc > 3)
        snprintf(word, sizeof(word), "%ls", argv[3]);

    swprintf(dir, MAX_PATH, L"%ls", argv[1]);
    swprintf(volume, 8, L"\\\\.\\%lc:", dir[0]);
    prepare();

    for (size_t r = 0; r < ARRAYSIZE(requests); r++)
        if (strstr(requests[r].name, word))
            check_leak(requests[r].name, requests[r].run, times);

    clean_up();
    printf("POOL_DONE\n");

    return 0;
}
