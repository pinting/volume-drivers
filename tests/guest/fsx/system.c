// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Commands for using up memory and creating a paging file.

#include "fsx.h"

NTSTATUS NTAPI NtCreatePagingFile(PUNICODE_STRING, PLARGE_INTEGER, PLARGE_INTEGER, ULONG);

int run_hog(int argc, wchar_t** argv) {
    unsigned long mib = wcstoul(argv[0], NULL, 10);
    size_t size = (size_t)mib << 20;
    uint8_t* memory = VirtualAlloc(NULL, size, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    if (!memory) {
        printf("HOG alloc of %lu MiB failed: %lu\n", mib, GetLastError());

        return 2;
    }

    for (size_t i = 0; i < size; i += 4096)
        memory[i] = (uint8_t)i;

    printf("HOG holding %lu MiB\n", mib);
    Sleep(wcstoul(argv[1], NULL, 10) * 1000);

    return 0;
}

int run_pagefile(int argc, wchar_t** argv) {
    LARGE_INTEGER size = { .QuadPart = (LONGLONG)wcstoul(argv[1], NULL, 10) << 20 };
    wchar_t path[MAX_PATH + 8];
    UNICODE_STRING name = { .Buffer = path };
    NTSTATUS status;

    enable_privilege(SE_CREATE_PAGEFILE_NAME);
    swprintf(path, ARRAYSIZE(path), L"\\??\\%ls", argv[0]);

    name.Length = (USHORT)(wcslen(path) * sizeof(wchar_t));
    name.MaximumLength = name.Length + sizeof(wchar_t);

    status = NtCreatePagingFile(&name, &size, &size, 0);

    if (status >= 0) {
        printf("PAGEFILE_CREATED\n");

        return 1;
    }

    printf("PAGEFILE_REFUSED %08lx\n", (unsigned long)status);

    return 0;
}
