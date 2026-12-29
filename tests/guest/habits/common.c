// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Functions shared by the checks.

#include "habits.h"

const wchar_t* dir;
const char* check_name;
bool failed;

void report(const char* fmt, ...) {
    va_list ap;

    if (!failed)
        printf("BAD %s:", check_name);

    printf(" ");
    va_start(ap, fmt);
    vprintf(fmt, ap);
    va_end(ap);
    printf(";");

    failed = true;
}

const wchar_t* get_path(const wchar_t* name) {
    static wchar_t buf[8][MAX_PATH];
    static int n;
    wchar_t* p = buf[n++ % 8];

    swprintf(p, MAX_PATH, L"%ls\\%ls", dir, name);

    p[MAX_PATH - 1] = 0;

    return p;
}

HANDLE open_file(const wchar_t* name, DWORD access, DWORD share, DWORD disposition, DWORD flags) {
    HANDLE h = CreateFileW(get_path(name), access, share, NULL, disposition, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        report("opening %ls: error %lu", name, GetLastError());

    return h;
}

void write_at(HANDLE h, uint64_t off, const void* data, DWORD len) {
    LARGE_INTEGER pos = { .QuadPart = (LONGLONG)off };
    DWORD n = 0;

    if (!SetFilePointerEx(h, pos, NULL, FILE_BEGIN) || !WriteFile(h, data, len, &n, NULL) || n != len)
        report("writing at %llu: error %lu", off, GetLastError());
}

bool has_at(HANDLE h, uint64_t off, const void* data, DWORD len) {
    LARGE_INTEGER pos = { .QuadPart = (LONGLONG)off };
    char* buf = calloc(1, len);
    DWORD n = 0;
    bool same;

    if (!SetFilePointerEx(h, pos, NULL, FILE_BEGIN) || !ReadFile(h, buf, len, &n, NULL))
        report("reading at %llu: error %lu", off, GetLastError());

    same = n == len && !memcmp(buf, data, len);

    free(buf);

    return same;
}

void make_file(const wchar_t* name, const char* text) {
    HANDLE h = open_file(name, GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    write_at(h, 0, text, (DWORD)strlen(text));
    CloseHandle(h);
}

bool has_content(const wchar_t* name, const char* text) {
    HANDLE h = open_file(name, GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    LARGE_INTEGER size = { 0 };
    bool same;

    GetFileSizeEx(h, &size);

    same = size.QuadPart == (LONGLONG)strlen(text) && has_at(h, 0, text, (DWORD)strlen(text));

    CloseHandle(h);

    return same;
}

LONGLONG get_time(void) {
    FILETIME ft;

    GetSystemTimePreciseAsFileTime(&ft);

    return ((LONGLONG)ft.dwHighDateTime << 32) | ft.dwLowDateTime;
}

LONGLONG get_write_time(HANDLE h) {
    FILE_BASIC_INFO b = { 0 };

    if (!GetFileInformationByHandleEx(h, FileBasicInfo, &b, sizeof(b)))
        report("asking for the times: error %lu", GetLastError());

    return b.LastWriteTime.QuadPart;
}

LONGLONG get_write_time_of(const wchar_t* name) {
    HANDLE h = open_file(name, FILE_READ_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);
    LONGLONG t = get_write_time(h);

    CloseHandle(h);

    return t;
}

bool rename_to(HANDLE h, const wchar_t* name, DWORD flags) {
    rename_request ri = { .Flags = flags };

    wcscpy(ri.FileName, get_path(name));

    ri.FileNameLength = (DWORD)(wcslen(ri.FileName) * sizeof(WCHAR));

    // FAT and exFAT only support the old version without flags
    return SetFileInformationByHandle(h, flags ? INFO_RENAME_EX : FileRenameInfo, &ri, sizeof(ri));
}

bool zero_range(HANDLE h, uint64_t from, uint64_t to) {
    FILE_ZERO_DATA_INFORMATION z = { .FileOffset.QuadPart = (LONGLONG)from, .BeyondFinalZero.QuadPart = (LONGLONG)to };
    DWORD n;

    return DeviceIoControl(h, FSCTL_SET_ZERO_DATA, &z, sizeof(z), NULL, 0, &n, NULL);
}

void fill_pages(HANDLE h, unsigned pages, char c) {
    static char page[4096];

    memset(page, c, sizeof(page));

    for (unsigned i = 0; i < pages; i++)
        write_at(h, i * 4096ull, page, sizeof(page));
}

void check_pages(HANDLE h, unsigned from, unsigned to, char c, const char* what) {
    static char page[4096];

    memset(page, c, sizeof(page));

    for (unsigned i = from; i < to; i++) {
        if (!has_at(h, i * 4096ull, page, sizeof(page))) {
            report("%s holds something else than was written, from page %u on", what, i);

            return;
        }
    }
}

NTSTATUS set_name(HANDLE h, ULONG class, const wchar_t* name, bool replace) {
    rename_request ri = { .Flags = replace };
    IO_STATUS_BLOCK iosb;

    // names of streams are used as they are
    if (name[0] != L':')
        wcscpy(ri.FileName, L"\\??\\");

    wcscat(ri.FileName, name[0] == L':' ? name : get_path(name));

    ri.FileNameLength = (DWORD)(wcslen(ri.FileName) * sizeof(WCHAR));

    return NtSetInformationFile(h, &iosb, &ri, sizeof(ri), (FILE_INFORMATION_CLASS)class);
}

void set_size(HANDLE h, LONGLONG size) {
    LARGE_INTEGER to = { .QuadPart = size };

    if (!SetFilePointerEx(h, to, NULL, FILE_BEGIN) || !SetEndOfFile(h))
        report("setting the size to %lld: error %lu", size, GetLastError());
}

HANDLE create_allocated(const wchar_t* name, LONGLONG space, ULONG disposition) {
    LARGE_INTEGER size = { .QuadPart = space };
    OBJECT_ATTRIBUTES attributes;
    IO_STATUS_BLOCK status_block;
    wchar_t path[MAX_PATH + 8];
    UNICODE_STRING string;
    NTSTATUS status;
    HANDLE h;

    swprintf(path, ARRAYSIZE(path), L"\\??\\%ls", get_path(name));
    RtlInitUnicodeString(&string, path);
    InitializeObjectAttributes(&attributes, &string, OBJ_CASE_INSENSITIVE, NULL, NULL);

    status = NtCreateFile(&h, GENERIC_READ | GENERIC_WRITE | SYNCHRONIZE, &attributes, &status_block, &size, 0,
                          SHARE_ALL, disposition, FILE_SYNCHRONOUS_IO_NONALERT | FILE_NON_DIRECTORY_FILE, NULL, 0);

    if (status >= 0)
        return h;

    report("creating %ls with %lld bytes allocated: %08lx", name, space, status);

    return INVALID_HANDLE_VALUE;
}
