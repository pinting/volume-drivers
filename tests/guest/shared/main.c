// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Files used by several threads or programs at the same time, like real programs do (tests F27,
// F28, F31, F32, F36, F40, F41, F48 and F56).
//
//     shared records <file> <threads> <seconds> <seed>
//         Threads write and read their own records in the same file. Each record is 700 bytes, so that several threads share
//         each page and sector. They use cached and write-through handles as well as a mapped view, and the file grows during
//         this. There are also blocks of 4 KiB further on, which use unbuffered writes. At the end this reads everything
//         again using new handles. Prints SHARED_OK.
//     shared sqlite <database> <processes> <seconds> <wal|delete|truncate>
//         Processes insert into the same SQLite database using Windows' own winsqlite3.dll, and count the transactions that
//         have been committed. At the end the database has to be intact and contain this many. Prints SQLITE_OK.
//     shared sqlite-ack <database> <wal|truncate|delete> <file>
//         A single process inserts into a new database until it gets killed, and writes the number of transactions committed
//         to <file> (F40).
//     shared sqlite-check <database> <transactions>
//         Checks such a database after a power cut. It has to be intact and contain at least this many. Prints SQLITE_OK.
//     shared mapped <directory>
//         Deletes a mapped file or replaces it by renaming, and fills the free space with other files. The view still has to
//         show the file's data (F31). Prints the result of each step, and MAPPED_DONE.
//     shared pages <directory> <seconds> <seed>
//         Does what a database does with its file and a virtual machine with its disk. It repeatedly writes 4 KiB pages in
//         different places and then flushes the file, with some files growing and shrinking (F36). Checks every page at the
//         end. Prints PAGES_OK.
//     shared slow <directory> <MiB>
//         Writes a large file to a slow disk using the cache, while another program uses small files on the same volume (F41).
//         Checks everything at the end. Prints how long the operations on small files took, and SLOW_OK.
//     shared readers <directory> <files> <threads> <seconds>
//         Threads open, read and close the files <directory>\f<number>, whatever happens to these (F32).
//     shared overtake <file> <seconds> <seed>
//         Overwrites a file with unbuffered requests while it's being read through the cache or a mapping for the first time
//         (F48). Once the writes are done, a read has to return the new data. Prints OVERTAKE_OK.
//     shared direct <file> <seconds> <seed>
//         Threads read and write the pages of a file with and without the cache, up to 32 unbuffered requests at a time (F56).
//         Every read has to return what was written last. The file is never mapped for writing. Prints DIRECT_OK.
//
// The exit code is 0 for success, and anything else is a failure which is described on stdout.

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
    { L"overtake", 3, run_overtake },
    { L"direct", 3, run_direct },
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
