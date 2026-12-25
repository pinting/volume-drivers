// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Files that are deleted while they are open (test E9).

#include "e4test.h"

// A file with two handles: one to delete it by, one that goes on.
typedef struct {
    HANDLE deleter, other;
    uint8_t* content;
    DWORD size;
} held_file;

static held_file hold_file(const wchar_t* path, DWORD size, uint64_t seed) {
    held_file f = { .size = size, .content = malloc(size) };

    f.deleter = open_file(path, GENERIC_READ | GENERIC_WRITE | DELETE, SHARE_ALL, CREATE_ALWAYS, 0);
    f.other = open_file(path, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    fill_pattern(f.content, size, seed);
    write_at(f.deleter, 0, f.content, size, "writing the file to be deleted");

    return f;
}

static void close_held(held_file* f) {
    CloseHandle(f->other);
    free(f->content);
}

// The name goes at once.
static void delete_as_posix(HANDLE h) {
    ULONG flags = 0x01 | 0x02; // FILE_DISPOSITION_DELETE and _POSIX_SEMANTICS
    IO_STATUS_BLOCK iosb;

    check(NtSetInformationFile(h, &iosb, &flags, sizeof(flags), INFO_DISPOSITION_EX),
          "FileDispositionInformationEx POSIX");

    CloseHandle(h);
}

// Until its last handle is closed the file can't be opened, but it's there.
static void check_delete_on_close(const wchar_t* path) {
    FILE_DISPOSITION_INFO disposition = { .DeleteFile = TRUE };
    held_file f = hold_file(path, 1 << 20, 333);
    HANDLE h;

    if (!SetFileInformationByHandle(f.deleter, FileDispositionInfo, &disposition, sizeof(disposition)))
        die("FileDispositionInfo");

    CloseHandle(f.deleter);

    h = CreateFileW(path, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    if (h != INVALID_HANDLE_VALUE || GetLastError() != ERROR_ACCESS_DENIED) // (of STATUS_DELETE_PENDING)
        fail("opening a delete-pending file: win32=%lu", h == INVALID_HANDLE_VALUE ? GetLastError() : 0);

    expect_at(f.other, 0, f.content, f.size, "doc.bin while its deletion is pending");
    close_held(&f);

    if (GetFileAttributesW(path) != INVALID_FILE_ATTRIBUTES)
        fail("doc.bin still exists");
}

// The name can be used again at once, and the handle that is left has the old file.
static void check_posix_delete(const wchar_t* path) {
    held_file f = hold_file(path, 1 << 20, 333);

    delete_as_posix(f.deleter);
    write_text(path, "replacement", 0);
    expect_at(f.other, 0, f.content, f.size, "the unlinked posix.bin");
    close_held(&f);
    expect_text(path, "replacement", 0);
}

int run_orphans(int argc, wchar_t** argv) {
    wchar_t path[PATH_SIZE];

    check_delete_on_close(join(path, argv[0], L"doc.bin"));
    check_posix_delete(join(path, argv[0], L"posix.bin"));
    printf("ORPHANS_OK\n");

    return 0;
}

int run_holdunlink(int argc, wchar_t** argv) {
    held_file f = hold_file(argv[0], 2 << 20, 444);

    FlushFileBuffers(f.deleter);
    delete_as_posix(f.deleter);
    FlushFileBuffers(f.other);
    printf("HOLD_READY\n");
    fflush(stdout);
    Sleep(600000);
    close_held(&f);

    return 0;
}
