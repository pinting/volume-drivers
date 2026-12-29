// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for names of files and directories, and for moving them.

#include "habits.h"

#define NT_NAME 9

// A directory isn't a volume, so asking it for its volume name mustn't return one.
void check_volume_of_a_folder(void) {
    wchar_t root[MAX_PATH];

    CreateDirectoryW(get_path(L"folder"), NULL);
    make_file(L"folder\\file", "file");

    if (!GetVolumePathNameW(get_path(L"folder\\file"), root, MAX_PATH) || wcslen(root) != 3)
        report("a file is on the volume %ls: error %lu", root, GetLastError());

    if (!GetVolumePathNameW(get_path(L"folder"), root, MAX_PATH) || wcslen(root) != 3)
        report("a folder is on the volume %ls: error %lu", root, GetLastError());
}

// Whether this is now the name of the file that h refers to.
static bool is_called(HANDLE h, const wchar_t* name) {
    wchar_t path[1024];
    DWORD n = GetFinalPathNameByHandleW(h, path, 1024, VOLUME_NAME_NONE);
    size_t len = wcslen(name);

    return n && n < 1024 && n > len && path[n - len - 1] == L'\\' && !wcscmp(path + n - len, name);
}

// If a file is renamed using one handle, all others use the new name as well, including for
// deleting it.
void check_renamed_through_another_handle(void) {
    FILE_DISPOSITION_INFO del = { TRUE };
    HANDLE before, h, after;

    make_file(L"old name", "renamed");

    before = open_file(L"old name", DELETE | GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    h = open_file(L"old name", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);
    after = open_file(L"old name", DELETE | GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    if (!rename_to(h, L"new name", 0))
        report("renaming a file with other handles: error %lu", GetLastError());

    if (!is_called(before, L"new name") || !is_called(h, L"new name") || !is_called(after, L"new name"))
        report("a handle has the old name: %d %d %d", is_called(before, L"new name"), is_called(h, L"new name"),
               is_called(after, L"new name"));

    if (!SetFileInformationByHandle(after, FileDispositionInfo, &del, sizeof(del)))
        report("deleting a renamed file through another handle: error %lu", GetLastError());

    CloseHandle(before);
    CloseHandle(h);
    CloseHandle(after);

    if (GetFileAttributesW(get_path(L"new name")) != INVALID_FILE_ATTRIBUTES)
        report("a renamed file is still there after it was deleted through another handle");
}

// If a directory were moved into itself it would no longer have a path, and looking up its name
// would never end.
void check_folder_into_itself(void) {
    static const wchar_t* const to[] = { L"a folder\\x", L"a folder\\below", L"a folder\\below\\x", L"A FOLDER\\x" };
    HANDLE h;

    CreateDirectoryW(get_path(L"a folder"), NULL);
    CreateDirectoryW(get_path(L"a folder\\below"), NULL);

    for (int i = 0; i < 4; i++) {
        NTSTATUS st;

        h = open_file(L"a folder", DELETE, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
        st = set_name(h, NT_RENAME, to[i], false);

        CloseHandle(h);

        if (NT_SUCCESS(st))
            report("a folder was moved to %ls", to[i]);
        else if (i == 0 && st != (NTSTATUS)0xc000000d /* STATUS_INVALID_PARAMETER */)
            report("moving a folder to %ls: %08lx", to[i], st);
    }

    if (!RemoveDirectoryW(get_path(L"a folder\\below")) || !RemoveDirectoryW(get_path(L"a folder")))
        report("the folder can't be deleted: error %lu", GetLastError());
}

// Characters not allowed in names, as programs might interpret such a name as a pattern.
void check_forbidden_characters(void) {
    make_file(L"allowed", "x");

    for (const wchar_t* c = L"*?<>\"|\x01\x1f"; *c; c++) {
        wchar_t name[] = L"b.d", below[] = L"b.d\\x";
        NTSTATUS st;
        HANDLE h;

        name[1] = below[1] = *c;

        for (int i = 0; i < 2; i++) {
            h = CreateFileW(get_path(i ? below : name), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, 0, NULL);

            if (h != INVALID_HANDLE_VALUE) {
                CloseHandle(h);
                report("a file with character %02x in its name was created", *c);
            } else if (GetLastError() != ERROR_INVALID_NAME)
                report("creating a file with character %02x in its path: error %lu", *c, GetLastError());
        }

        for (int i = 0; i < 2; i++) {
            h = open_file(L"allowed", DELETE | FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);
            st = set_name(h, i ? NT_LINK : NT_RENAME, name, false);

            CloseHandle(h);

            if (st != (NTSTATUS)0xc0000033 /* STATUS_OBJECT_NAME_INVALID */)
                report("%s a name with character %02x: %08lx", i ? "linking to" : "renaming to", *c, st);
        }
    }

    DeleteFileW(get_path(L"allowed"));
}

// Adding a second name doesn't change what the first one is.
void check_names_of_links(void) {
    wchar_t name[MAX_PATH];
    int found = 0, seen = 0;
    DWORD n = MAX_PATH;
    HANDLE f;

    make_file(L"first name", "x");

    if (!CreateHardLinkW(get_path(L"second name"), get_path(L"first name"), NULL)) {
        report("making a link: error %lu", GetLastError());

        return;
    }

    f = FindFirstFileNameW(get_path(L"first name"), 0, &n, name);

    if (f == INVALID_HANDLE_VALUE) {
        report("listing the names: error %lu", GetLastError());

        return;
    }

    do {
        const wchar_t* last = wcsrchr(name, L'\\');

        seen++;

        if (last && !wcscmp(last + 1, L"first name"))
            found |= 1;

        if (last && !wcscmp(last + 1, L"second name"))
            found |= 2;

        n = MAX_PATH;
    } while (FindNextFileNameW(f, &n, name));

    FindClose(f);

    if (seen != 2 || found != 3)
        report("of its two names %s%s%s listed (%d)", found & 1 ? "the first" : "", found == 3 ? " and " : "",
               found & 2 ? "the second" : "", seen);

    DeleteFileW(get_path(L"second name"));
}

// Checks that we get the length of a name, and as much of it as fits, whatever the size of the
// buffer.
static void check_length_of(const wchar_t* name) {
    HANDLE h = open_file(name, GENERIC_READ, SHARE_ALL, OPEN_ALWAYS, 0);
    static const ULONG large[] = { 0xfffe, 0x10000, 0x10002, 0x10010, 0x20000 };
    uint8_t *whole, *part;
    IO_STATUS_BLOCK io;
    NTSTATUS st;
    ULONG len;

    if (h == INVALID_HANDLE_VALUE)
        return;

    whole = calloc(1, 0x20000);
    part = malloc(0x20000);
    st = NtQueryInformationFile(h, &io, whole, 0x1000, (FILE_INFORMATION_CLASS)NT_NAME);
    len = *(ULONG*)whole;

    if (st || io.Information != 4 + len || len / sizeof(WCHAR) < wcslen(name) ||
        memcmp(whole + 4 + len - wcslen(name) * sizeof(WCHAR), name, wcslen(name) * sizeof(WCHAR)))
        report("the name: %08lx, %lu bytes", st, len);
    else {
        for (ULONG n = 8; n < 4 + len; n += 2) {
            memset(part, 0xee, 0x1000);

            st = NtQueryInformationFile(h, &io, part, n, (FILE_INFORMATION_CLASS)NT_NAME);

            if (st != (NTSTATUS)0x80000005 || *(ULONG*)part != len || memcmp(part + 4, whole + 4, n - 4) ||
                part[n] != 0xee)
                report("with %lu bytes of %lu: %08lx, a length of %lu", n, 4 + len, st, *(ULONG*)part);
        }

        for (int i = 0; i < 5; i++) {
            st = NtQueryInformationFile(h, &io, part, large[i], (FILE_INFORMATION_CLASS)NT_NAME);

            if (st || memcmp(part, whole, 4 + len))
                report("with %lx bytes: %08lx, a length of %lu", large[i], st, *(ULONG*)part);
        }
    }

    free(whole);
    free(part);
    CloseHandle(h);
}

void check_length_of_a_name(void) {
    check_length_of(L"how long is this name");
}

void check_length_of_a_streams_name(void) {
    check_length_of(L"how long:is the stream's");
    DeleteFileW(get_path(L"how long:is the stream's")); // the harness doesn't compare streams
}

// If the buffer is too small, the caller gets told which size is enough.
void check_list_of_names(void) {
    enum { SMALL = 32 }; // the header and an entry without its name

    static const wchar_t* const names[] = { L"one", L"another", L"a third one", L"4" };
    struct {
        ULONG needed, returned;
        BYTE entries[1024];
    } links = { 0 };
    HANDLE h;
    IO_STATUS_BLOCK iosb;
    NTSTATUS status;

    make_file(names[0], "x");

    for (size_t i = 1; i < ARRAYSIZE(names); i++) {
        DeleteFileW(get_path(names[i]));

        if (!CreateHardLinkW(get_path(names[i]), get_path(names[0]), NULL))
            report("making the link %ls: error %lu", names[i], GetLastError());
    }

    h = open_file(names[0], FILE_READ_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

    status = NtQueryInformationFile(h, &iosb, &links, SMALL, NT_HARD_LINKS);

    if (status != STATUS_MORE_NAMES || links.needed > sizeof(links))
        report("with a small buffer: %08lx, %lu bytes needed", status, links.needed);
    else {
        status = NtQueryInformationFile(h, &iosb, &links, links.needed, NT_HARD_LINKS);

        if (status < 0 || links.returned != ARRAYSIZE(names))
            report("with the size that it said: %08lx, %lu names", status, links.returned);
    }

    CloseHandle(h);

    for (size_t i = 0; i < ARRAYSIZE(names); i++) {
        DeleteFileW(get_path(names[i]));
    }
}

// Directories only have one name, and we get an error if the buffer is too small for anything.
void check_links_of_others(void) {
    struct {
        ULONG needed, returned, next, pad;
        LONGLONG parent;
        ULONG length;
        WCHAR name[300];
    } links;
    static const struct {
        const wchar_t* path;
        const wchar_t* name;
    } others[] = { { L"has a name", L"has a name" }, { L"has a name\\file", L"file" }, { L"has a name\\file:stream", L"file" } };
    static const ULONG small[] = { 0, 8, 28, 31, 32 };
    BY_HANDLE_FILE_INFORMATION folder;
    IO_STATUS_BLOCK iosb;
    NTSTATUS status;
    HANDLE h;

    CreateDirectoryW(get_path(L"has a name"), NULL);
    make_file(L"has a name\\file", "x");
    make_file(L"has a name\\file:stream", "x");

    h = open_file(L"has a name", FILE_READ_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    GetFileInformationByHandle(h, &folder);
    CloseHandle(h);

    for (size_t i = 0; i < ARRAYSIZE(others); i++) {
        h = open_file(others[i].path, FILE_READ_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
        status = NtQueryInformationFile(h, &iosb, &links, sizeof(links), NT_HARD_LINKS);

        if (status || links.returned != 1 || links.next || links.length != wcslen(others[i].name) ||
            memcmp(links.name, others[i].name, links.length * sizeof(WCHAR)))
            report("%ls: %08lx, %lu names", others[i].path, status, links.returned);
        else if (links.needed != ((28 + links.length * sizeof(WCHAR) + 7) & ~7ull) || iosb.Information != links.needed)
            report("%ls: %lu bytes needed, %lu returned", others[i].path, links.needed, (ULONG)iosb.Information);

        if (i && links.parent != (LONGLONG)((ULONGLONG)folder.nFileIndexHigh << 32 | folder.nFileIndexLow))
            report("%ls: another folder", others[i].path);

        CloseHandle(h);
    }

    h = open_file(L"has a name\\file", FILE_READ_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

    for (size_t i = 0; i < ARRAYSIZE(small); i++) {
        NTSTATUS expected = small[i] < 32 ? 0xC0000004 : 0x80000005;

        status = NtQueryInformationFile(h, &iosb, &links, small[i], NT_HARD_LINKS);

        if (status != expected)
            report("with %lu bytes: %08lx instead of %08lx", small[i], status, expected);
    }

    CloseHandle(h);
    DeleteFileW(get_path(L"has a name\\file"));
    RemoveDirectoryW(get_path(L"has a name"));
}
