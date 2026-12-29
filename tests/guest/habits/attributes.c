// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for extended attributes.

#include "habits.h"

typedef struct {
    ULONG next;
    UCHAR flags, name_len;
    USHORT value_len;
    CHAR name[4];
} extended_attribute;

// missing from winternl.h
NTSTATUS NTAPI NtSetEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG);
NTSTATUS NTAPI NtQueryEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, BOOLEAN, PVOID, ULONG, PULONG, BOOLEAN);

// NTFS converts the names of attributes to upper case. WinExt4 doesn't, as they're case-sensitive
// on Linux. Either way the caller's list mustn't change, as it could be in read-only memory.
void check_callers_eas(void) {
    extended_attribute* list = VirtualAlloc(NULL, 4096, MEM_COMMIT, PAGE_READWRITE);
    HANDLE h = open_file(L"callers", FILE_ALL_ACCESS, SHARE_ALL, CREATE_ALWAYS, 0);
    char got[64] = { 0 };
    IO_STATUS_BLOCK iosb;
    DWORD old;
    NTSTATUS st;

    list->name_len = 5;
    list->value_len = 1;

    memcpy(list->name, "lower\0v", 8);

    if (!VirtualProtect(list, 4096, PAGE_READONLY, &old))
        report("VirtualProtect: error %lu", GetLastError());

    st = NtSetEaFile(h, &iosb, list, offsetof(extended_attribute, name) + 7);

    if (st < 0)
        report("setting one from read-only memory: %08lx", (unsigned long)st);

    if (memcmp(list->name, "lower", 5))
        report("the caller's list was changed: %.5s", list->name);

    st = NtQueryEaFile(h, &iosb, got, sizeof(got), FALSE, NULL, 0, NULL, TRUE);

    if (st < 0 || _stricmp(((extended_attribute*)got)->name, "lower") ||
        got[offsetof(extended_attribute, name) + 6] != 'v')
        report("read back: %08lx, %.5s", (unsigned long)st, ((extended_attribute*)got)->name);

    CloseHandle(h);
    DeleteFileW(get_path(L"callers"));
    VirtualFree(list, 0, MEM_RELEASE);
}

#define LIST_SIZE 200000

typedef struct {
    unsigned first, second; // sizes in bytes, or 0 for none
} value_sizes;

// Creates a list of one or two attributes and returns its size.
static ULONG make_list(char* list, value_sizes sizes) {
    const unsigned values[] = { sizes.first, sizes.second };
    ULONG size = 0;

    memset(list, 0, LIST_SIZE);

    for (int i = 0; i < 2 && values[i]; i++) {
        extended_attribute* e = (extended_attribute*)(list + size);

        e->name_len = 2;
        e->value_len = (USHORT)values[i];
        e->name[0] = 'E';
        e->name[1] = (char)('A' + i);

        memset(&e->name[3], 'a' + i, values[i]);

        size += offsetof(extended_attribute, name) + 3 + values[i];

        if (i == 0 && values[1]) {
            size = (size + 3) & ~3u;
            e->next = size;
        }
    }

    return size;
}

static bool is_refusal(NTSTATUS status) {
    return status == (NTSTATUS)0xC000004F || status == (NTSTATUS)0xC0000050 || status == (NTSTATUS)0x80000014;
}

static void check_sizes(value_sizes sizes, char* list, char* got) {
    ULONG size = make_list(list, sizes);
    HANDLE h = open_file(L"attributes", FILE_ALL_ACCESS, SHARE_ALL, CREATE_ALWAYS, 0);
    IO_STATUS_BLOCK iosb;
    NTSTATUS status = NtSetEaFile(h, &iosb, list, size);

    if (!FlushFileBuffers(h))
        report("%u + %u bytes: flushing: error %lu", sizes.first, sizes.second, GetLastError());

    CloseHandle(h);

    h = open_file(L"attributes", FILE_ALL_ACCESS, SHARE_ALL, OPEN_EXISTING, 0);

    if (status >= 0) {
        memset(got, 0, LIST_SIZE);

        status = NtQueryEaFile(h, &iosb, got, LIST_SIZE, FALSE, NULL, 0, NULL, TRUE);

        if (status < 0 || iosb.Information != size || memcmp(got, list, size))
            report("%u + %u bytes: read back otherwise: %08lx, %lu bytes", sizes.first, sizes.second, status,
                   (unsigned long)iosb.Information);
    } else if (!is_refusal(status))
        printf("EAs of %u + %u bytes: %08lx\n", sizes.first, sizes.second, status);

    CloseHandle(h);
    make_file(L"after the attributes", "x");

    if (!DeleteFileW(get_path(L"attributes")) || !DeleteFileW(get_path(L"after the attributes")))
        report("%u + %u bytes: deleting: error %lu", sizes.first, sizes.second, GetLastError());
}

// Extended attributes that are too large get refused, the others are kept, and the volume carries
// on working.
void check_large_eas(void) {
    static const value_sizes sizes[] = { { 1024, 0 }, { 4000, 0 }, { 15 * 1024, 0 }, { 17 * 1024, 0 }, { 40000, 0 },
                                         { 9000, 9000 }, { 40000, 40000 }, { 65000, 65000 }, { 65535, 0 } };

    char* list = malloc(LIST_SIZE);
    char* got = malloc(LIST_SIZE);

    for (size_t i = 0; i < ARRAYSIZE(sizes); i++)
        check_sizes(sizes[i], list, got);

    free(list);
    free(got);
}
