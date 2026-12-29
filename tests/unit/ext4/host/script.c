// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Runs scripts that make changes. These can have the following lines, with P being a path:
//   mkdir P MODE                    create P MODE
//   symlink P TARGET                mknod P c|b|p|s MAJOR MINOR
//   write P OFFSET SIZE SEED        trunc P SIZE
//   falloc P OFFSET SIZE FLAGS      link OLD NEW [replace]
//   rename OLD NEW [noreplace]      unlink P
//   setxattr P NAME SIZE SEED       rmxattr P NAME
//   mvxattr P OLD NEW
//   dos P VALUE|none                isdos P VALUE|none (Windows' attributes)
//   names P DIRECTORY COUNT         check that P has this many names, both with and without looking
//   in DIRECTORY first
//   chmod P MODE                    chown P UID GID
//   utime P SECONDS NANOSECONDS     chproj P ID
//   mksym P TARGET                  turn an empty file into a symlink
//   label TEXT                      commit
//   hold P, release P               keep a file open
//   list P COUNT                    print the next names of the script's only listing (0 for all
//   that are left)
//   nomem N SEED                    from now on make one in N allocations fail at random (0 for
//   none)
//   crash                           cut the power, so that nothing else reaches the disk
// A line after "expect ERROR" (E4_ERR_* without the prefix) has to fail with this error. A line
// starting with "try " prints "try LINE RESULT" and carries on if there's an error. The byte
// written at offset o of a file is byte o % 4 (little-endian) of (o / 4 * 2654435761 ^ SEED *
// 40503). If E4_TRACE_LINES is set "@ LINE" is printed after each line that has been completed, so
// that a crash test knows how far it got.

#include <stdlib.h>
#include <string.h>

#include "e4walk.h"

#define LINE_SIZE 8192
#define WORDS_MAX 8
#define BLANKS " \t\r\n"

static const char* get_error_name(int err) {
    static const struct {
        const char* name;
        int err;
    } names[] = {
        { "OK", 0 },
        { "IO", E4_ERR_IO },
        { "CORRUPT", E4_ERR_CORRUPT },
        { "NOENT", E4_ERR_NOENT },
        { "NOTDIR", E4_ERR_NOTDIR },
        { "ISDIR", E4_ERR_ISDIR },
        { "EXIST", E4_ERR_EXIST },
        { "NOSPC", E4_ERR_NOSPC },
        { "ROFS", E4_ERR_ROFS },
        { "NOTEMPTY", E4_ERR_NOTEMPTY },
        { "INVAL", E4_ERR_INVAL },
        { "NAMETOOLONG", E4_ERR_NAMETOOLONG },
        { "FBIG", E4_ERR_FBIG },
        { "PERM", E4_ERR_PERM },
        { "UNSUPP", E4_ERR_UNSUPP },
        { "RANGE", E4_ERR_RANGE },
        { "NODATA", E4_ERR_NODATA },
        { "MLINK", E4_ERR_MLINK },
        { "ACCESS", E4_ERR_ACCESS },
        { "BUSY", E4_ERR_BUSY },
        { "DQUOT", E4_ERR_DQUOT },
        { "LOOP", E4_ERR_LOOP },
    };

    for (size_t i = 0; i < COUNT(names); i++)
        if (names[i].err == err)
            return names[i].name;

    return "?";
}

static int run_line(const char* text) {
    char line[LINE_SIZE];
    char* words[WORDS_MAX + 1] = { 0 };
    int count = 0;

    strcpy(line, text);

    for (char* word = strtok(line, BLANKS); word && count < WORDS_MAX; word = strtok(NULL, BLANKS))
        words[count++] = word;

    if (!count || words[0][0] == '#')
        return 0;

    return run_operation(words, count);
}

// Returns whether the result of a line was as expected.
static bool check_line(const char* line, int number, const char* expected) {
    int err = run_line(line);
    const char* result = get_error_name(err);

    if (!strcmp(expected, result))
        return true;

    fprintf(stderr, "e4walk: line %d (%.*s): %s (%s), expected %s\n", number, (int)strcspn(line, "\r\n"), line, result,
            e4_strerror(err), expected);

    return false;
}

static int run_lines(FILE* file) {
    bool trace = getenv("E4_TRACE_LINES") != NULL;
    char line[LINE_SIZE];
    char expected[32] = "OK";

    if (trace)
        setvbuf(stdout, NULL, _IOLBF, 0);

    for (int number = 1; fgets(line, sizeof(line), file); number++) {
        if (sscanf(line, "expect %31s", expected) == 1)
            continue;

        if (!strncmp(line, "try ", 4))
            printf("try %d %s\n", number, get_error_name(run_line(line + 4)));
        else if (check_line(line, number, expected))
            strcpy(expected, "OK");
        else
            return 1;

        if (trace)
            printf("@ %d\n", number);
    }

    return 0;
}

int run_script(const char* path) {
    FILE* file = strcmp(path, "-") ? fopen(path, "r") : stdin;
    int code;

    if (!file) {
        perror(path);

        return 2;
    }

    code = run_lines(file);

    release_all();

    if (file != stdin)
        fclose(file);

    return code;
}
