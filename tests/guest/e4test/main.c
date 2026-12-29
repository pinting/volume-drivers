// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// e4test.exe runs in the guest, and tests the features of WinExt4 that are specific to ext4 (E3 to
// E18).
//
//     names <dir>                        creates all sorts of names and reads them back (E3)
//     dirs <dir> <files> [long]          creates a large directory, then deletes, renames and looks up files in it (E4)
//     files <dir> holes|truncate|frag|ranges|big1k|16t  the layout of files (E5)
//     links <dir>                        hard links and symlinks (E6)
//     xattrs <dir> [big]                 extended attributes (E7)
//     storm <dir> <log> <seed> <seconds>  creates and renames files, and logs those that must have reached the disk (E8)
//     orphans <dir>                      files that get deleted while they're open (E9)
//     holdunlink <file>                  keeps a deleted file open until the process is killed (E9)
//     times <dir>                        times from 1938 to 2445 (E10)
//     casefold <root>                    case-insensitive directories (E12)
//     large <root>                       a volume of more than 16 TiB (E13)
//     offline <letter> <disk number>     dismounts the volume and takes its disk offline before it can be mounted again
//     rawwrite <letter> [dismount]       locks the volume and overwrites the start of it, like a program that formats it
//
// Each command prints "<COMMAND>_OK" at the end if it was successful.

#include "e4test.h"

typedef struct {
    const wchar_t* name;
    int least; // minimum number of arguments
    int (*run)(int argc, wchar_t** argv);
} command;

static const command commands[] = {
    { L"names", 1, run_names },
    { L"dirs", 2, run_dirs },
    { L"files", 2, run_files },
    { L"links", 1, run_links },
    { L"xattrs", 1, run_xattrs },
    { L"orphans", 1, run_orphans },
    { L"holdunlink", 1, run_holdunlink },
    { L"times", 1, run_times },
    { L"casefold", 1, run_casefold },
    { L"storm", 4, run_storm },
    { L"large", 1, run_large },
    { L"offline", 2, run_offline },
    { L"rawwrite", 1, run_rawwrite },
};

int wmain(int argc, wchar_t** argv) {
    for (size_t i = 0; argc > 1 && i < ARRAYSIZE(commands); i++) {
        if (!wcscmp(argv[1], commands[i].name) && argc - 2 >= commands[i].least)
            return commands[i].run(argc - 2, argv + 2);
    }

    fprintf(stderr, "usage: see e4test/main.c\n");

    return 1;
}
