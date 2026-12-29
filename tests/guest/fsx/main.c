// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// File-level data integrity exerciser for the WinLUKS integration tests (runs in the Windows VM).
//
//   fsx fsx <file> <seed> <ops> <maxsize> <model_out>
//       Random operations on one file through a buffered, an unbuffered (FILE_FLAG_NO_BUFFERING)
//       and a write-through handle, memory mappings, truncation/extension and FSCTL_SET_ZERO_DATA,
//       checked against an in-memory model after every read. Writes the model to model_out at
//       the end (on another volume) so the file can be compared again after a remount. A maxsize
//       of a few KiB (8192 at least) is for how small files are stored, within their metadata say.
//
//   fsx journal <dir> <acklog> <seed> <seconds>
//       A deterministic sequence of durable operations (create+flush, in-place overwrite+flush,
//       truncate+flush, delete+directory flush, atomic replace by rename): after each one has
//       been made durable, "<op> <k>" is appended to acklog (write-through + flush, on another
//       volume). After a power cut, JournalCheck() in tests/internal/common/pattern replays the acked operations
//       and checks the volume holds exactly what was acknowledged.
//
//   fsx through <dir> <acklog> <seed> <seconds>
//       The same, but nothing is flushed: the files are opened with FILE_FLAG_WRITE_THROUGH, and
//       replaced with MOVEFILE_WRITE_THROUGH.
//
//   fsx fsx-flushed ...
//       Like fsx, but every write through a mapping is flushed, for NTFS (see random.c).
//
//   fsx fill <dir> <seed>
//       Writes 4 MiB files until the volume is full, then checks that the error was a clean
//       "disk full" and that every file written before is intact.
//
//   fsx verifyfill <dir> <seed>
//       Re-checks the files written by fill (after a remount).
//
//   fsx pagefile <path> <MiB>
//       Tries to create a paging file there (NtCreatePagingFile). Prints PAGEFILE_CREATED or
//       PAGEFILE_REFUSED <NTSTATUS>; exit 0 if refused.
//
//   fsx append <file> <threads> <records> <cached|through|direct>
//       Threads that each append records to the file through a handle of their own, as programs
//       do that share a log: every record has to be there, whole and in its thread's order.
//
//   fsx tail <file>
//       Bytes written past the end of a file through a mapped view, which the last page keeps in
//       memory: whatever way the file grows over them later, they read as zeros. Prints TAIL_OK.
//
//   fsx hog <MiB> <seconds>
//       Commits and touches that much memory and holds it.
//
//   fsx handles <process.exe> <X:>
//       Counts the file handles processes with that image name hold on files of drive X:.
//       Prints "HANDLES <n>" and the paths. Needs SeDebugPrivilege (administrators).
//
// Exit code 0 means success; anything else is a failure, explained on stdout.
// The content generator must stay in sync with Bytes() in tests/internal/common/pattern.

#include "fsx.h"

typedef struct {
    const wchar_t* name;
    int arguments;
    int (*run)(int argc, wchar_t** argv);
} command;

static const command commands[] = {
    { L"fsx", 5, run_fsx },
    { L"fsx-flushed", 5, run_fsx_flushed },
    { L"fsx-cuts", 5, run_fsx_cuts },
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
