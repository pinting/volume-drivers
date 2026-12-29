// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// The file that gets allocated before the disk is full.

#include "full.h"

#define PAGES 12288
#define ID 0xFFFFFFFFull

static HANDLE own;
static bool is_written[PAGES];
static int written, refused;

void create_own(void) {
    FILE_ALLOCATION_INFO allocation = { .AllocationSize.QuadPart = (LONGLONG)PAGES * ALIGN };
    FILE_END_OF_FILE_INFO end = { .EndOfFile.QuadPart = (LONGLONG)PAGES * ALIGN };
    wchar_t path[MAX_PATH];

    swprintf(path, MAX_PATH, L"%ls\\own", directory);

    own = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_NEW, 0, NULL);

    if (own == INVALID_HANDLE_VALUE ||
        !SetFileInformationByHandle(own, FileAllocationInfo, &allocation, sizeof(allocation)) ||
        !SetFileInformationByHandle(own, FileEndOfFileInfo, &end, sizeof(end)))
        fail("a file that has its space: error %lu", GetLastError());
}

// Writes some of the pages, with different ones in each round.
void write_own(uint8_t* buf, int round, int rounds) {
    for (int i = 2 * round + 1; i < PAGES && !failed; i += 2 * rounds) {
        OVERLAPPED at = { .Offset = i * ALIGN };
        DWORD done = 0;

        make_content(buf, ID, at.Offset, ALIGN);

        if (WriteFile(own, buf, ALIGN, &done, &at) && done == ALIGN) {
            is_written[i] = true;
            written++;
        } else if (is_disk_full(GetLastError()))
            refused++;
        else
            fail("writing into a file that has its space: error %lu", GetLastError());
    }

    if (!FlushFileBuffers(own))
        fail("flushing the file that has its space: error %lu", GetLastError());
}

void check_own(uint8_t* want, uint8_t* got) {
    for (int i = 0; i < PAGES && !failed; i++) {
        OVERLAPPED at = { .Offset = i * ALIGN };
        DWORD size = 0;

        memset(want, 0, ALIGN);

        if (is_written[i])
            make_content(want, ID, at.Offset, ALIGN);

        if (!ReadFile(own, got, ALIGN, &size, &at) || size != ALIGN)
            fail("reading page %d of the file that has its space: error %lu", i, GetLastError());
        else if (memcmp(want, got, ALIGN))
            fail("page %d of the file that has its space (%s) reads back wrong", i,
                 is_written[i] ? "written" : "never written");
    }

    CloseHandle(own);
    printf("own space: %d pages written, %d refused\n", written, refused);
}
