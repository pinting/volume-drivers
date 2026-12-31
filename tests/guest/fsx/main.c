// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks the integrity of data in files, for the integration tests of WinLUKS. This runs in the
// Windows VM.
//
//     fsx fsx <file> <seed> <ops> <maxsize> <model_out>
//         Does random operations on a file, using buffered, unbuffered (FILE_FLAG_NO_BUFFERING) and write-through handles,
//         memory mappings, truncation and extension, and FSCTL_SET_ZERO_DATA. Every read is compared with a model in
//         memory. At the end the model is written to model_out (on another volume), so that the file can be compared again
//         after remounting. A maxsize of a few KiB (at least 8192) is for testing how small files are stored, for instance
//         within the metadata.
//     fsx journal <dir> <acklog> <seed> <seconds>
//         Does a predetermined sequence of durable operations: create+flush, overwrite in place+flush, truncate+flush,
//         delete+directory flush, and atomic replacement by renaming. Once each one is durable, this appends "<op> <k>" to
//         acklog, which is on another volume and uses write-through and flushing. After a power cut, JournalCheck() in
//         tests/internal/common/pattern repeats the operations in the log, and checks that the volume contains exactly these.
//     fsx through <dir> <acklog> <seed> <seconds>
//         The same, but doesn't flush anything. Files are opened with FILE_FLAG_WRITE_THROUGH, and replaced using
//         MOVEFILE_WRITE_THROUGH.
//     fsx fsx-ntfs ...
//         The same as fsx, but without what NTFS itself gets wrong, see random.c.
//     fsx fsx-unmapped ...
//         The same as fsx, but the file is never mapped for writing.
//     fsx fill <dir> <seed>
//         Writes 4 MiB files until the volume is full. Checks that the error is "disk full" and that all previous files are
//         intact.
//     fsx verifyfill <dir> <seed>
//         Checks the files written by fill again, after remounting.
//     fsx pagefile <path> <MiB>
//         Tries to create a paging file (NtCreatePagingFile). Prints PAGEFILE_CREATED or PAGEFILE_REFUSED <NTSTATUS>, and
//         returns 0 if it was refused.
//     fsx append <file> <threads> <records> <cached|through|direct>
//         Several threads append records to the file, each with its own handle, like programs that share a log. All records
//         have to be complete, and those of each thread in order.
//     fsx tail <file>
//         Uses a mapped view to write beyond the end of a file, which stays in the memory of its last page. However the file
//         gets extended after that, these bytes have to be zeroes. Prints TAIL_OK.
//     fsx hog <MiB> <seconds>
//         Allocates and touches this much memory, and keeps it.
//     fsx handles <process.exe> <X:>
//         Counts the handles that processes with this image name have for files on drive X:. Prints "HANDLES <n>" and the
//         paths. This needs SeDebugPrivilege, i.e. an administrator.
//
// The exit code is 0 for success, and anything else is a failure which is described on stdout. The
// generator for the contents has to be kept in sync with Bytes() in tests/internal/common/pattern.

#include "fsx.h"

typedef struct {
    const wchar_t* name;
    int arguments;
    int (*run)(int argc, wchar_t** argv);
} command;

static const command commands[] = {
    { L"fsx", 5, run_fsx },
    { L"fsx-ntfs", 5, run_fsx_ntfs },
    { L"fsx-cuts", 5, run_fsx_cuts },
    { L"fsx-unmapped", 5, run_fsx_unmapped },
    { L"journal", 4, run_journal },
    { L"through", 4, run_through },
    { L"fill", 2, run_fill },
    { L"verifyfill", 2, run_verifyfill },
    { L"pagefile", 2, run_pagefile },
    { L"append", 4, run_append },
    { L"tail", 1, run_tail },
    { L"hog", 2, run_hog },
    { L"handles", 2, run_handles },
};

int wmain(int argc, wchar_t** argv) {
    setvbuf(stdout, NULL, _IONBF, 0);

    for (size_t i = 0; argc > 1 && i < ARRAYSIZE(commands); i++) {
        if (!wcscmp(argv[1], commands[i].name) && argc - 2 == commands[i].arguments)
            return commands[i].run(argc - 2, argv + 2);
    }

    printf("usage: see fsx/main.c\n");

    return 64;
}
