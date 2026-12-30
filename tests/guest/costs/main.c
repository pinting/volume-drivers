// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Measures operations that get slower if a volume has many files, a big directory, or fragmented
// files or free space (tests P9 to P12), forced writes (P14), and does everyday work whose writes to the
// disk get counted from outside (P15). Each result is printed as "RESULT name value".
//
//   costs files DIR COUNT           creates, renames and deletes many small files, with commits
//   costs fragmented DIR MB         uses a volume whose free space consists of many small pieces.
//                                   MB determines how many files are created to do this.
//   costs make-directory DIR COUNT  creates a directory with many files
//   costs use-directory DIR COUNT   lists and changes this directory, which should be after a remount
//   costs prepare-overwrite DIR     creates the file for the next command
//   costs overwrite DIR COUNT [flush]
//                                   writes 4 KB to random places in the file, optionally followed by
//                                   a flush each time
//   costs prepare-forced DIR        creates the files for the next command
//   costs forced DIR COUNT KIND     forces COUNT writes to the disk, see forced.c for the kinds
//   costs wear DIR COUNT KIND       does one kind of everyday work, see wear.c for the kinds
//   costs bases                     prints the base addresses of all drivers, for profiling
//
// Prints COSTS_OK at the end if nothing has failed.

#include "costs.h"

char data[MIB];

double get_ms(void) {
    static LARGE_INTEGER frequency;
    LARGE_INTEGER now;

    if (!frequency.QuadPart)
        QueryPerformanceFrequency(&frequency);

    QueryPerformanceCounter(&now);

    return (double)now.QuadPart * 1000 / (double)frequency.QuadPart;
}

uint32_t next_random(void) {
    static uint64_t state = 0x9e3779b97f4a7c15ull;

    state ^= state << 13;
    state ^= state >> 7;
    state ^= state << 17;

    return (uint32_t)(state >> 16);
}

void fail(const char* what) {
    printf("FAILED %s: error %lu\n", what, GetLastError());
    fflush(stdout);
    ExitProcess(1);
}

HANDLE open_file(const char* path, DWORD access, DWORD disposition, DWORD flags) {
    HANDLE h = CreateFileA(path, access, SHARE_ALL, NULL, disposition, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        fail(path);

    return h;
}

void write_all(HANDLE h, const void* buf, DWORD size) {
    DWORD done;

    if (!WriteFile(h, buf, size, &done, NULL) || done != size)
        fail("writing");
}

void write_at(HANDLE h, uint64_t offset, const void* buf, DWORD size) {
    LARGE_INTEGER position = { .QuadPart = (LONGLONG)offset };

    if (!SetFilePointerEx(h, position, NULL, FILE_BEGIN))
        fail("seeking");

    write_all(h, buf, size);
}

void flush_file(HANDLE h) {
    if (!FlushFileBuffers(h))
        fail("flushing");
}

void create_file(const char* path, DWORD size, bool flush) {
    HANDLE h = open_file(path, GENERIC_WRITE, CREATE_NEW, 0);

    if (size)
        write_all(h, data, size);

    if (flush)
        flush_file(h);

    CloseHandle(h);
}

void delete_file(const char* path) {
    if (!DeleteFileA(path))
        fail("deleting");
}

void flush_volume(const char* dir, const char* name) {
    char path[] = "\\\\.\\X:";
    HANDLE h;
    double start;

    path[4] = dir[0];
    h = open_file(path, GENERIC_READ | GENERIC_WRITE, OPEN_EXISTING, 0);
    start = get_ms();
    flush_file(h);
    printf("RESULT %s_flush ms=%.1f\n", name, get_ms() - start);
    CloseHandle(h);
}

int main(int argc, char** argv) {
    const char* command = argc > 1 ? argv[1] : "";
    int count = argc > 3 ? atoi(argv[3]) : 0;

    for (size_t i = 0; i < sizeof(data); i++)
        data[i] = (char)next_random();

    if (!strcmp(command, "files") && count > 0)
        run_files(argv[2], count);
    else if (!strcmp(command, "fragmented") && count > 0)
        run_fragmented(argv[2], count);
    else if (!strcmp(command, "make-directory") && count > 3)
        make_directory(argv[2], count);
    else if (!strcmp(command, "use-directory") && count > 0)
        use_directory(argv[2], count);
    else if (!strcmp(command, "prepare-overwrite") && argc > 2)
        prepare_overwrite(argv[2]);
    else if (!strcmp(command, "overwrite") && count > 0)
        run_overwrite(argv[2], count, argc > 4);
    else if (!strcmp(command, "prepare-forced") && argc > 2)
        prepare_forced(argv[2]);
    else if (!strcmp(command, "forced") && count > 0 && argc > 4)
        run_forced(argv[2], count, argv[4]);
    else if (!strcmp(command, "wear") && count > 0 && argc > 4)
        run_wear(argv[2], count, argv[4]);
    else if (!strcmp(command, "bases"))
        print_bases();
    else {
        fprintf(stderr, "usage: see tests/guest/costs/main.c\n");
        return 2;
    }

    printf("COSTS_OK\n");

    return 0;
}
