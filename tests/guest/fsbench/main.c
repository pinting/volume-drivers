// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// fsbench <dir> [runs [phase]] is a filesystem benchmark for comparing volumes with NTFS, ext4
// (WinExt4), WinLUKS and BitLocker. It runs every workload several times (3 by default) and prints
// the median.
//
// - Large file (384 MiB), unbuffered: sequential 1 MiB writes and reads at QD8, and random 4 KiB
//   reads and writes at QD1 and QD32, using overlapped I/O with a completion port.
// - Buffered: sequential 1 MiB writes with FlushFileBuffers at the end (256 MiB and 1 GiB), and reads.
// - Small files (2,000 of 4 KiB in one directory): create + write + close, enumerate
//   (FindFirstFile), stat (GetFileAttributesEx), unbuffered open + read + close, rename, delete.
//
// If a phase is given (create, enum, stat, read, rename, delete), it only runs this step of the
// small files workload once, using the files left by a previous "create". The phases buffered,
// buffered_huge, random_write and random_read create their own file. This is for profiling, e.g. with e4diag perf.
//
// Prints a single line, RESULT key=value ..., with MB/s in MiB per second, *_iops in operations per
// second, and the numbers for small files in files per second.

#include "fsbench.h"

#define SMALL_BLOCK 4096u // for random I/O
#define MAX_RUNS 9
#define LIST_PASSES 5
#define HUGE_RUNS 4

enum {
    SEQ_WRITE, SEQ_READ, RANDOM_READ, RANDOM_READ_QUEUED, RANDOM_WRITE, RANDOM_WRITE_QUEUED, BUFFERED_WRITE,
    BUFFERED_WRITE_HUGE, BUFFERED_READ, SMALL_CREATE, SMALL_LIST, SMALL_QUERY, SMALL_READ, SMALL_RENAME, SMALL_DELETE, METRICS
};

static const char* const names[METRICS] = {
    "seq_w_direct", "seq_r_direct", "rr1_iops", "rr32_iops", "rw1_iops", "rw32_iops", "buf_seq_w", "buf_huge_w", "buf_seq_r",
    "sm_create", "sm_enum", "sm_stat", "sm_read", "sm_rename", "sm_del",
};

double get_seconds(void) {
    static LARGE_INTEGER frequency;
    LARGE_INTEGER now;

    if (!frequency.QuadPart)
        QueryPerformanceFrequency(&frequency);

    QueryPerformanceCounter(&now);

    return (double)now.QuadPart / (double)frequency.QuadPart;
}

void fail(const char* what) {
    fprintf(stderr, "FSBENCH_ERROR: %s (error %lu)\n", what, GetLastError());
    exit(1);
}

uint64_t next_random(uint64_t* state) {
    *state ^= *state << 13;
    *state ^= *state >> 7;
    *state ^= *state << 17;

    return *state;
}

void fill_pattern(void* data, size_t size, uint64_t seed) {
    uint64_t* words = data;

    for (size_t i = 0; i < size / 8; i++)
        words[i] = next_random(&seed);
}

static int compare(const void* a, const void* b) {
    double x = *(const double*)a, y = *(const double*)b;

    return (x > y) - (x < y);
}

static double get_median(double* values, int count) {
    qsort(values, (size_t)count, sizeof(double), compare);

    return count % 2 ? values[count / 2] : (values[count / 2 - 1] + values[count / 2]) / 2;
}

static void delete_large(const wchar_t* path) {
    if (!DeleteFileW(path))
        fail("DeleteFile");
}

// Measures unbuffered I/O. Returns MiB or requests per second.
static double measure_direct(const wchar_t* path, direct_load load, uint64_t seed) {
    double seconds = run_direct(path, &load, seed);

    return (load.random ? (double)load.requests : (double)(LARGE_SIZE >> 20)) / seconds;
}

static void show_buffered(void) {
    printf("buffered: created in %.1f ms, written in %.0f ms, flushed in %.0f ms; writes:%s\n", buffered_parts[0] * 1000,
           buffered_parts[1] * 1000, buffered_parts[2] * 1000, buffered_waits);
}

static void measure_large(const wchar_t* path, int run, double* rates) {
    const uint64_t blocks = LARGE_SIZE / LARGE_BLOCK, reads = 0xDEADBEEF87654321ull + run;
    const uint64_t writes = 0xCAFEBABE12345678ull + run;
    double seconds = 0;

    DeleteFileW(path);
    create_large(path);

    rates[SEQ_WRITE] = measure_direct(path, (direct_load){ LARGE_BLOCK, 8, blocks, true, false }, 0x12345678);
    rates[SEQ_READ] = measure_direct(path, (direct_load){ LARGE_BLOCK, 8, blocks, false, false }, 0x12345678);
    rates[RANDOM_READ] = measure_direct(path, (direct_load){ SMALL_BLOCK, 1, 8000, false, true }, reads);
    rates[RANDOM_READ_QUEUED] = measure_direct(path, (direct_load){ SMALL_BLOCK, 32, 24000, false, true }, reads);
    rates[RANDOM_WRITE] = measure_direct(path, (direct_load){ SMALL_BLOCK, 1, 4000, true, true }, writes);
    rates[RANDOM_WRITE_QUEUED] = measure_direct(path, (direct_load){ SMALL_BLOCK, 32, 16000, true, true }, writes);

    check_stamps(path);
    delete_large(path);

    // Windows writes dirty pages once a second, so let the runs begin at different times in between
    for (int i = 0; i < HUGE_RUNS; i++) {
        Sleep(1000 + i * 1000 / HUGE_RUNS);
        seconds += write_buffered(path, BUFFERED_HUGE_SIZE);
        show_buffered();
        delete_large(path);
    }

    rates[BUFFERED_WRITE_HUGE] = HUGE_RUNS * (double)(BUFFERED_HUGE_SIZE >> 20) / seconds;

    rates[BUFFERED_WRITE] = (double)(BUFFERED_SIZE >> 20) / write_buffered(path, BUFFERED_SIZE);
    show_buffered();
    rates[BUFFERED_READ] = (double)(BUFFERED_SIZE >> 20) / read_buffered(path);

    delete_large(path);
}

static double measure_small(int (*step)(const wchar_t* dir), const wchar_t* dir) {
    double start = get_seconds();
    int count = step(dir);

    return count / (get_seconds() - start);
}

static int list_passes(const wchar_t* dir) {
    int count = 0;

    for (int pass = 0; pass < LIST_PASSES; pass++)
        count += list_small(dir);

    return count;
}

static int delete_renamed(const wchar_t* dir) {
    return delete_small(dir, L"r");
}

static void measure_all_small(const wchar_t* dir, double* rates) {
    if (!CreateDirectoryW(dir, NULL) && GetLastError() != ERROR_ALREADY_EXISTS)
        fail("CreateDirectory");

    rates[SMALL_CREATE] = measure_small(create_small, dir);
    rates[SMALL_LIST] = measure_small(list_passes, dir);
    rates[SMALL_QUERY] = measure_small(query_small, dir);
    rates[SMALL_READ] = measure_small(read_small, dir);
    rates[SMALL_RENAME] = measure_small(rename_small, dir);
    rates[SMALL_DELETE] = measure_small(delete_renamed, dir);

    RemoveDirectoryW(dir);
}

static int run_phase(const wchar_t* dir, const wchar_t* phase) {
    double start = get_seconds(), seconds;
    int count = 0;

    if (!wcscmp(phase, L"buffered") || !wcscmp(phase, L"buffered_huge")) {
        const uint64_t size = !wcscmp(phase, L"buffered") ? BUFFERED_SIZE : BUFFERED_HUGE_SIZE;
        wchar_t path[MAX_PATH];

        swprintf(path, MAX_PATH, L"%ls_large.bin", dir);

        for (int i = 0; i < 5; i++) {
            write_buffered(path, size);
            show_buffered();
            delete_large(path);
        }

        count = 5;
    } else if (!wcscmp(phase, L"random_write") || !wcscmp(phase, L"random_read")) {
        const bool write = !wcscmp(phase, L"random_write");
        wchar_t path[MAX_PATH];

        swprintf(path, MAX_PATH, L"%ls_large.bin", dir);
        create_large(path);

        count = 20000;
        printf("%.0f per second\n", measure_direct(path, (direct_load){ SMALL_BLOCK, 1, count, write, true }, 0xCAFEBABE12345678ull));

        delete_large(path);
    } else if (!wcscmp(phase, L"create")) {
        CreateDirectoryW(dir, NULL);

        count = create_small(dir);
    } else if (!wcscmp(phase, L"enum")) {
        for (int pass = 0; pass < 20; pass++)
            count += list_small(dir);
    } else if (!wcscmp(phase, L"stat")) {
        for (int pass = 0; pass < 5; pass++)
            count += query_small(dir);
    } else if (!wcscmp(phase, L"read"))
        count = read_small(dir);
    else if (!wcscmp(phase, L"rename"))
        count = rename_small_and_back(dir);
    else if (!wcscmp(phase, L"delete")) {
        count = delete_small(dir, L"f");
        RemoveDirectoryW(dir);
    } else {
        fprintf(stderr, "unknown phase %ls\n", phase);

        return 2;
    }

    seconds = get_seconds() - start;

    printf("RESULT phase=%ls ops=%d seconds=%.3f per_second=%.1f\n", phase, count, seconds, count / seconds);

    return 0;
}

static void print_run(int run, const double* rates) {
    fprintf(stderr, "run %d:", run + 1);

    for (int m = 0; m < METRICS; m++)
        fprintf(stderr, " %s=%.0f", names[m], rates[m]);

    fprintf(stderr, "\n");
}

static void run_all(const wchar_t* path, const wchar_t* dir, int runs) {
    double rates[METRICS], values[METRICS][MAX_RUNS];

    for (int run = 0; run < runs; run++) {
        measure_large(path, run, rates);
        measure_all_small(dir, rates);
        print_run(run, rates);

        for (int m = 0; m < METRICS; m++)
            values[m][run] = rates[m];
    }

    printf("RESULT runs=%d", runs);

    for (int m = 0; m < METRICS; m++)
        printf(" %s=%.1f", names[m], get_median(values[m], runs));

    printf("\n");
}

int wmain(int argc, wchar_t** argv) {
    int runs = argc > 2 ? _wtoi(argv[2]) : 3;
    wchar_t path[MAX_PATH], dir[MAX_PATH];

    if (argc < 2) {
        fprintf(stderr, "usage: fsbench <dir> [runs [phase]]\n");

        return 2;
    }

    if (runs < 1 || runs > MAX_RUNS)
        runs = 3;

    swprintf(path, MAX_PATH, L"%ls\\fsbench_large.bin", argv[1]);
    swprintf(dir, MAX_PATH, L"%ls\\fsbench_small", argv[1]);

    if (argc > 3)
        return run_phase(dir, argv[3]);

    run_all(path, dir, runs);

    return 0;
}
