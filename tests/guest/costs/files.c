// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Many small files, and commits while another program is reading.

#include "costs.h"

#define DIRECTORIES 50
#define SMALL 300 // size of a small file

static const char* root;
static volatile LONG stop;
static double worst, total;
static long reads;

// Returns the path of file number i. The result stays valid for the next call.
static const char* name_file(int i, char kind) {
    static char paths[2][MAX_PATH];
    static int current;

    current ^= 1;
    snprintf(paths[current], MAX_PATH, "%s\\d%02d\\%c%06d.txt", root, i % DIRECTORIES, kind, i);

    return paths[current];
}

static DWORD WINAPI read_randomly(void* path) {
    HANDLE h = open_file(path, GENERIC_READ, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING);
    void* buf = VirtualAlloc(NULL, 4096, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    while (!stop) {
        LARGE_INTEGER offset = { .QuadPart = (LONGLONG)(next_random() % 4096) * 4096 };
        double start = get_ms(), took;
        DWORD done;

        if (!SetFilePointerEx(h, offset, NULL, FILE_BEGIN) || !ReadFile(h, buf, 4096, &done, NULL))
            fail("reading");

        took = get_ms() - start;
        total += took;
        reads++;

        if (took > worst)
            worst = took;
    }

    CloseHandle(h);

    return 0;
}

// Commits everything, and measures how much this delays another thread's reads.
static void flush_with_reader(const char* name, char* big) {
    HANDLE reader;

    stop = 0;
    worst = total = 0;
    reads = 0;
    reader = CreateThread(NULL, 0, read_randomly, big, 0, NULL);

    Sleep(20);
    flush_volume(root, name);

    stop = 1;
    WaitForSingleObject(reader, INFINITE);
    CloseHandle(reader);

    printf("RESULT %s_reads_meanwhile n=%ld avg_ms=%.3f worst_ms=%.1f\n", name, reads, total / (double)reads, worst);
}

static void print_each(const char* name, double start, int count) {
    printf("RESULT %s us=%.1f\n", name, (get_ms() - start) * 1000 / count);
    fflush(stdout);
}

static void rename_file(const char* from, const char* to, DWORD flags) {
    if (!MoveFileExA(from, to, flags))
        fail("renaming");
}

static void look_up_files(int count) {
    double start = get_ms();
    int looked = 0;

    for (int i = 0; i < count; i += 7, looked++) {
        if (GetFileAttributesA(name_file(i, 'a')) == INVALID_FILE_ATTRIBUTES)
            fail("querying");
    }

    print_each("stat_after_commit", start, looked);
}

// Saves files the way editors do, by writing a new file and renaming it over the old one.
static void save_files(int count) {
    char temporary[MAX_PATH];
    double start = get_ms();

    snprintf(temporary, MAX_PATH, "%s\\tmp.txt", root);

    for (int i = 0; i < count; i++) {
        create_file(temporary, 5000, true);
        rename_file(temporary, name_file(i, 's'), MOVEFILE_REPLACE_EXISTING);
    }

    print_each("safe_save", start, count);
}

void run_files(const char* dir, int count) {
    char path[MAX_PATH], big[MAX_PATH];
    double start;
    HANDLE h;

    root = dir;
    CreateDirectoryA(dir, NULL);

    for (int i = 0; i < DIRECTORIES; i++) {
        snprintf(path, MAX_PATH, "%s\\d%02d", dir, i);
        CreateDirectoryA(path, NULL);
    }

    snprintf(big, MAX_PATH, "%s\\big.bin", dir);
    h = open_file(big, GENERIC_WRITE, CREATE_ALWAYS, 0);

    for (int i = 0; i < 16; i++)
        write_all(h, data, sizeof(data));

    CloseHandle(h);
    flush_volume(dir, "start");

    start = get_ms();

    for (int i = 0; i < count; i++)
        create_file(name_file(i, 'a'), SMALL, false);

    print_each("create", start, count);
    flush_with_reader("create", big);
    look_up_files(count);

    for (int round = 0; round < 3; round++) {
        start = get_ms();

        for (int i = 0; i < 200; i++)
            create_file(name_file(round * 1000 + i, 's'), SMALL, true);

        print_each("create_and_flush", start, 200);
    }

    save_files(200);

    start = get_ms();

    for (int i = 0; i < count; i++)
        rename_file(name_file(i, 'a'), name_file(i, 'b'), 0);

    print_each("rename", start, count);
    flush_with_reader("rename", big);

    start = get_ms();

    for (int i = 0; i < count; i++)
        delete_file(name_file(i, 'b'));

    print_each("delete", start, count);
    flush_with_reader("delete", big);
}
