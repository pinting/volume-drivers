// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Files used by several threads or programs at once, as real ones do (tests F27, F28, F31, F32, F36, F40 and F41).
//
//   shared records <file> <threads> <seconds> <seed>
//       Threads that write and read back records of their own in one file. The records are 700
//       bytes, so that each page and sector is shared by several threads, and go through cached and
//       write-through handles and a mapped view, while the file grows; a second kind, 4 KiB blocks
//       further on, is written unbuffered. At the end, everything is read again through new handles.
//       Prints SHARED_OK.
//
//   shared sqlite <database> <processes> <seconds> <wal|delete|truncate>
//       Processes that insert into one SQLite database (Windows' own winsqlite3.dll) and count what
//       they were told is committed. At the end the database has to be sound and to hold that much.
//       Prints SQLITE_OK.
//
//   shared sqlite-ack <database> <wal|truncate|delete> <file>
//       One process that inserts into a new database until it's killed, and writes to <file> how many
//       transactions it was told are committed (F40).
//
//   shared sqlite-check <database> <transactions>
//       Such a database, after a power cut: it has to be sound, and to hold at least that many. Prints SQLITE_OK.
//
//   shared mapped <directory>
//       A mapped file is deleted, or replaced by a rename, and other files take the free space: the
//       view still has the file's data (F31). Prints what each step did, and MAPPED_DONE.
//
//   shared pages <directory> <seconds> <seed>
//       What a database does to its file and a virtual machine to its disk: some 4 KiB pages here and there are
//       written, then the file is flushed, again and again, in files that also grow and shrink (F36). Every page is
//       checked at the end. Prints PAGES_OK.
//
//   shared slow <directory> <MiB>
//       A big file is written to a slow disk, through the cache, while another program uses small files on the same
//       volume (F41). Everything is checked at the end. Prints how long the small things took, and SLOW_OK.
//
//   shared readers <directory> <files> <threads> <seconds>
//       Threads that open, read and close files <directory>\f<number>, whatever happens to them (F32).
//
// Exit code 0 means success; anything else is a failure, explained on stdout.

#include "shared.h"

typedef struct {
    const wchar_t* name;
    int arguments;
    int (*run)(int argc, wchar_t** argv);
} command;

static const command commands[] = {
    { L"records", 4, run_records },
    { L"sqlite", 4, run_sqlite },
    { L"sqlite-ack", 3, run_sqlite_ack },
    { L"sqlite-check", 2, run_sqlite_check },
    { L"sqlite-worker", 3, run_sqlite_worker },
    { L"mapped", 1, run_mapped },
    { L"pages", 3, run_pages },
    { L"slow", 2, run_slow },
    { L"readers", 4, run_readers },
};

int wmain(int argc, wchar_t** argv) {
    setvbuf(stdout, NULL, _IONBF, 0);

    for (size_t i = 0; argc > 1 && i < ARRAYSIZE(commands); i++) {
        if (!wcscmp(argv[1], commands[i].name) && argc - 2 == commands[i].arguments)
            return commands[i].run(argc - 2, argv + 2);
    }

    printf("usage: see shared/main.c\n");

    return 2;
}
