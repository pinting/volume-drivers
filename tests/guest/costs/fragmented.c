// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Fragmented free space and fragmented files.

#include "costs.h"

#define SMALL 8192
#define BLOCK 4096
#define OVERWRITTEN (64u * MIB)

static char path[MAX_PATH];

static const char* name_small(const char* dir, int i) {
    snprintf(path, MAX_PATH, "%s\\d%d\\s%d", dir, i / 1000, i);
    return path;
}

static const char* name_in(const char* dir, const char* name) {
    snprintf(path, MAX_PATH, "%s\\%s", dir, name);
    return path;
}

static int get_free_mb(const char* dir) {
    ULARGE_INTEGER available;

    if (!GetDiskFreeSpaceExA(dir, &available, NULL, NULL))
        fail("querying the free space");

    return (int)(available.QuadPart >> 20);
}

static void create_small_files(const char* dir, int count) {
    double start = get_ms();

    for (int i = 0; i <= count / 1000; i++) {
        snprintf(path, MAX_PATH, "%s\\d%d", dir, i);
        CreateDirectoryA(path, NULL);
    }

    for (int i = 0; i < count; i++)
        create_file(name_small(dir, i), SMALL, false);

    printf("RESULT small_files us=%.1f\n", (get_ms() - start) * 1000 / count);
    flush_volume(dir, "small");
}

static void fill_volume(const char* dir) {
    HANDLE h = open_file(name_in(dir, "fill"), GENERIC_WRITE, CREATE_ALWAYS, 0);
    int mb = get_free_mb(dir) - 60;

    for (int i = 0; i < mb; i++) {
        DWORD done;

        if (!WriteFile(h, data, sizeof(data), &done, NULL)) {
            printf("RESULT filled %d of %d\n", i, mb);
            break;
        }
    }

    CloseHandle(h);
    flush_volume(dir, "fill");
}

static void delete_every_other(const char* dir, int count) {
    double start = get_ms();

    for (int i = 0; i < count; i += 2)
        delete_file(name_small(dir, i));

    printf("RESULT delete_half us=%.1f\n", (get_ms() - start) * 2000 / count);
    flush_volume(dir, "delete_half");
    flush_volume(dir, "again");
}

static void write_sequentially(const char* dir, const char* name, int mb) {
    HANDLE h = open_file(name_in(dir, name), GENERIC_WRITE, CREATE_ALWAYS, 0);
    double start = get_ms();

    for (int i = 0; i < mb; i++)
        write_all(h, data, sizeof(data));

    flush_file(h);
    printf("RESULT seq_write MB/s=%.1f\n", mb * 1000 / (get_ms() - start));
    CloseHandle(h);
}

static void read_sequentially(const char* dir, const char* name) {
    HANDLE h = open_file(name_in(dir, name), GENERIC_READ, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING);
    void* buf = VirtualAlloc(NULL, MIB, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    double start = get_ms();
    DWORD done;
    int mb = 0;

    while (ReadFile(h, buf, MIB, &done, NULL) && done)
        mb++;

    printf("RESULT seq_read MB/s=%.1f\n", mb * 1000 / (get_ms() - start));
    CloseHandle(h);
    VirtualFree(buf, 0, MEM_RELEASE);
}

static void write_randomly(const char* dir) {
    HANDLE h = open_file(name_in(dir, "random"), GENERIC_WRITE, CREATE_ALWAYS, 0);
    double start = get_ms();

    for (int i = 0; i < 2000; i++)
        write_at(h, (uint64_t)(next_random() % 4096) * BLOCK, data, BLOCK);

    flush_file(h);
    printf("RESULT random_4k us=%.1f\n", (get_ms() - start) * 1000 / 2000);
    start = get_ms();

    for (int i = 0; i < 300; i++) {
        write_at(h, (uint64_t)(next_random() % 4096) * BLOCK, data, BLOCK);
        flush_file(h);
    }

    printf("RESULT forced_4k us=%.1f\n", (get_ms() - start) * 1000 / 300);
    CloseHandle(h);
}

static void create_with_flushes(const char* dir) {
    double start = get_ms();

    for (int i = 0; i < 300; i++) {
        snprintf(path, MAX_PATH, "%s\\f%d", dir, i);
        create_file(path, 9000, true);
    }

    printf("RESULT create_and_flush us=%.1f\n", (get_ms() - start) * 1000 / 300);
}

static void delete_big(const char* dir, const char* name, const char* result) {
    double start = get_ms();

    delete_file(name_in(dir, name));
    printf("RESULT %s ms=%.1f\n", result, get_ms() - start);
    flush_volume(dir, result);
}

void run_fragmented(const char* dir, int mb) {
    int count = mb * 64, available;

    CreateDirectoryA(dir, NULL);
    create_small_files(dir, count);
    fill_volume(dir);
    delete_every_other(dir, count);

    // give the filesystem time to make the space available
    Sleep(2000);
    available = get_free_mb(dir);
    printf("RESULT free MB=%d\n", available);

    write_sequentially(dir, "seq1", available / 4);
    write_sequentially(dir, "seq2", available / 4);
    flush_volume(dir, "seq");
    read_sequentially(dir, "seq1");
    write_randomly(dir);
    create_with_flushes(dir);
    delete_big(dir, "seq1", "delete");
    delete_big(dir, "fill", "delete_big");
}

void prepare_overwrite(const char* dir) {
    HANDLE h = open_file(name_in(dir, "overwritten.bin"), GENERIC_WRITE, CREATE_ALWAYS, 0);

    for (uint32_t i = 0; i < OVERWRITTEN / MIB; i++)
        write_all(h, data, sizeof(data));

    flush_file(h);
    CloseHandle(h);
}

void run_overwrite(const char* dir, int count, bool flush) {
    HANDLE h = open_file(name_in(dir, "overwritten.bin"), GENERIC_WRITE, OPEN_EXISTING, 0);
    double start = get_ms(), worst = 0;

    for (int i = 0; i < count; i++) {
        double before = get_ms(), took;

        data[0] = (char)i;
        write_at(h, (uint64_t)(next_random() % (OVERWRITTEN / BLOCK)) * BLOCK, data, BLOCK);

        if (flush)
            flush_file(h);

        took = get_ms() - before;

        if (took > worst)
            worst = took;
    }

    printf("RESULT overwrite n=%d us=%.1f max_ms=%.1f\n", count, (get_ms() - start) * 1000 / count, worst);
    CloseHandle(h);
}
