// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi
//
// fsbench <dir> [runs [phase]]: a file system benchmark for comparing NTFS, ext4 (WinExt4), WinLUKS and
// BitLocker volumes. Every workload runs `runs` times (default 3); the median is reported.
//
//   large file (384 MiB), unbuffered: sequential 1 MiB QD8 write and read, random 4 KiB QD1 and
//   QD32 read and write (overlapped I/O on an I/O completion port)
//   large file, buffered: 1 MiB sequential write (+ FlushFileBuffers) and read
//   small files (2,000 x 4 KiB in one directory): create + write + close, enumerate
//   (FindFirstFile), stat (GetFileAttributesEx), unbuffered open + read + close, rename, delete
//
// A phase (create, enum, stat, read, rename, delete) runs only that step of the small-file
// workload once, on the files an earlier "create" left (for profiling, e.g. e4diag perf).
//
// Prints one line: RESULT key=value ... (MB/s are MiB per second, *_iops operations per second,
// small-file numbers files per second).

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <wchar.h>

#define LARGE_BYTES (384ull << 20)
#define SEQ_BLK (1u << 20)
#define RND_BLK 4096u
#define SMALL_COUNT 2000
#define SMALL_SIZE 4096u
#define MAX_RUNS 9

static double now_sec(void) {
    static LARGE_INTEGER freq;
    LARGE_INTEGER t;

    if (!freq.QuadPart)
        QueryPerformanceFrequency(&freq);

    QueryPerformanceCounter(&t);

    return (double)t.QuadPart / (double)freq.QuadPart;
}

static uint64_t xorshift64(uint64_t* s) {
    uint64_t x = *s;
    x ^= x << 13;
    x ^= x >> 7;
    x ^= x << 17;

    return *s = x;
}

static void fill_pattern(uint8_t* buf, size_t len, uint64_t seed) {
    uint64_t* p = (uint64_t*)buf;

    for (size_t i = 0; i < len / 8; i++)
        p[i] = xorshift64(&seed);
}

static void fail(const char* what) {
    fprintf(stderr, "FSBENCH_ERROR: %s (error %lu)\n", what, GetLastError());
    exit(1);
}

typedef struct {
    OVERLAPPED ov;
    uint8_t* buf;
} io_slot;

static HANDLE open_direct(const wchar_t* path, DWORD access, DWORD disp) {
    HANDLE h = CreateFileW(path, access, 0, NULL, disp, FILE_FLAG_NO_BUFFERING | FILE_FLAG_OVERLAPPED, NULL);

    if (h == INVALID_HANDLE_VALUE)
        fail("CreateFile (unbuffered)");

    return h;
}

// Every 4 KiB page a direct write puts down starts with its own file offset, so that
// check_stamps can tell that the data landed where it was sent, whichever slot sent it.
static void stamp(uint8_t* buf, uint64_t off, DWORD len) {
    for (DWORD p = 0; p + 8 <= len; p += 4096)
        *(uint64_t*)(buf + p) = off + p;
}

static int submit(HANDLE h, io_slot* s, uint64_t off, DWORD len, int write) {
    if (write)
        stamp(s->buf, off, len);

    ZeroMemory(&s->ov, sizeof(s->ov));

    s->ov.Offset = (DWORD)off;
    s->ov.OffsetHigh = (DWORD)(off >> 32);
    BOOL ok = write ? WriteFile(h, s->buf, len, NULL, &s->ov) : ReadFile(h, s->buf, len, NULL, &s->ov);

    return ok || GetLastError() == ERROR_IO_PENDING;
}

// Overlapped unbuffered I/O: `ops` requests of `blk` bytes, sequential or random over the file,
// `qd` in flight. Returns seconds.
static double run_direct(const wchar_t* path, DWORD blk, int qd, uint64_t ops, int write, int random, uint64_t seed) {
    HANDLE h = open_direct(path, write ? GENERIC_READ | GENERIC_WRITE : GENERIC_READ, OPEN_EXISTING);
    HANDLE iocp = CreateIoCompletionPort(h, NULL, 0, 1);
    io_slot* slots = calloc((size_t)qd, sizeof(io_slot));
    uint64_t nblk = LARGE_BYTES / blk, next = 0, submitted = 0;
    int inflight = 0;

    if (!iocp || !slots)
        fail("CreateIoCompletionPort");

    for (int i = 0; i < qd; i++) {
        slots[i].buf = VirtualAlloc(NULL, blk, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

        if (!slots[i].buf)
            fail("VirtualAlloc");

        fill_pattern(slots[i].buf, blk, seed + (uint64_t)i);
    }

    double t0 = now_sec();

    for (int i = 0; i < qd && submitted < ops; i++, submitted++, inflight++) {
        uint64_t off = (random ? xorshift64(&seed) % nblk : next++) * blk;

        if (!submit(h, &slots[i], off, blk, write))
            fail(write ? "WriteFile" : "ReadFile");
    }

    while (inflight > 0) {
        DWORD xfer = 0;
        ULONG_PTR key = 0;
        LPOVERLAPPED ov = NULL;

        if (!GetQueuedCompletionStatus(iocp, &xfer, &key, &ov, INFINITE))
            fail("GetQueuedCompletionStatus");

        if (xfer != blk) {
            fprintf(stderr, "FSBENCH_ERROR: short transfer %lu\n", xfer);
            exit(1);
        }

        inflight--;

        if (submitted < ops) {
            uint64_t off = (random ? xorshift64(&seed) % nblk : next++) * blk;

            if (!submit(h, (io_slot*)ov, off, blk, write))
                fail(write ? "WriteFile" : "ReadFile");

            submitted++;
            inflight++;
        }
    }

    if (write && !FlushFileBuffers(h))
        fail("FlushFileBuffers");

    double dt = now_sec() - t0;

    for (int i = 0; i < qd; i++)
        VirtualFree(slots[i].buf, 0, MEM_RELEASE);

    free(slots);
    CloseHandle(iocp);
    CloseHandle(h);

    return dt;
}

// Reads the large file back through the cache: every page must carry its stamp.
static void check_stamps(const wchar_t* path) {
    HANDLE h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, FILE_FLAG_SEQUENTIAL_SCAN, NULL);
    uint8_t* b = malloc(SEQ_BLK);
    DWORD got;

    if (h == INVALID_HANDLE_VALUE || !b)
        fail("CreateFile (check)");

    for (uint64_t off = 0; off < LARGE_BYTES; off += SEQ_BLK) {
        if (!ReadFile(h, b, SEQ_BLK, &got, NULL) || got != SEQ_BLK)
            fail("ReadFile (check)");

        for (DWORD p = 0; p < SEQ_BLK; p += 4096)
            if (*(uint64_t*)(b + p) != off + p) {
                fprintf(stderr, "FSBENCH_ERROR: the page at %llu holds %llu's data\n", (unsigned long long)(off + p),
                        (unsigned long long)*(uint64_t*)(b + p));

                exit(1);
            }
    }

    free(b);
    CloseHandle(h);
}

static void make_large(const wchar_t* path) {
    HANDLE h = open_direct(path, GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS);
    LARGE_INTEGER sz;
    sz.QuadPart = (LONGLONG)LARGE_BYTES;

    if (!SetFilePointerEx(h, sz, NULL, FILE_BEGIN) || !SetEndOfFile(h))
        fail("SetEndOfFile");

    CloseHandle(h);
}

static double buffered_write(const wchar_t* path, uint8_t* buf) {
    double t0 = now_sec();
    HANDLE h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, NULL);

    if (h == INVALID_HANDLE_VALUE)
        fail("CreateFile (buffered)");

    for (uint64_t off = 0; off < LARGE_BYTES; off += SEQ_BLK) {
        DWORD w = 0;

        if (!WriteFile(h, buf, SEQ_BLK, &w, NULL) || w != SEQ_BLK)
            fail("WriteFile (buffered)");
    }

    if (!FlushFileBuffers(h))
        fail("FlushFileBuffers (buffered)");

    CloseHandle(h);

    return now_sec() - t0;
}

static double buffered_read(const wchar_t* path, uint8_t* buf) {
    double t0 = now_sec();
    HANDLE h = CreateFileW(path, GENERIC_READ, 0, NULL, OPEN_EXISTING, FILE_FLAG_SEQUENTIAL_SCAN, NULL);

    if (h == INVALID_HANDLE_VALUE)
        fail("CreateFile (buffered read)");

    for (uint64_t off = 0; off < LARGE_BYTES; off += SEQ_BLK) {
        DWORD r = 0;

        if (!ReadFile(h, buf, SEQ_BLK, &r, NULL) || r != SEQ_BLK)
            fail("ReadFile (buffered)");
    }

    CloseHandle(h);

    return now_sec() - t0;
}

static void small_name(wchar_t* out, size_t n, const wchar_t* dir, const wchar_t* prefix, int i) {
    _snwprintf(out, n, L"%ls\\%ls%05d.dat", dir, prefix, i);

    out[n - 1] = 0;
}

typedef struct {
    double create, enumerate, stat, read, rename, del;
} small_times;

static small_times small_files(const wchar_t* dir) {
    small_times t;
    wchar_t p[MAX_PATH], q[MAX_PATH];
    static uint8_t data[SMALL_SIZE];
    uint8_t* aligned = VirtualAlloc(NULL, SMALL_SIZE, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    double t0;

    fill_pattern(data, sizeof(data), 0xA1B2C3D4E5F60718ull);

    if (!CreateDirectoryW(dir, NULL) && GetLastError() != ERROR_ALREADY_EXISTS)
        fail("CreateDirectory");

    t0 = now_sec();

    for (int i = 0; i < SMALL_COUNT; i++) {
        small_name(p, MAX_PATH, dir, L"f", i);

        HANDLE h = CreateFileW(p, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, NULL);
        DWORD w = 0;

        if (h == INVALID_HANDLE_VALUE)
            fail("small create");

        if (!WriteFile(h, data, SMALL_SIZE, &w, NULL) || w != SMALL_SIZE)
            fail("small write");

        CloseHandle(h);
    }

    t.create = now_sec() - t0;

    t0 = now_sec();

    for (int pass = 0; pass < 5; pass++) {
        WIN32_FIND_DATAW fd;
        int n = 0;

        _snwprintf(p, MAX_PATH, L"%ls\\*", dir);

        HANDLE f = FindFirstFileExW(p, FindExInfoBasic, &fd, FindExSearchNameMatch, NULL, FIND_FIRST_EX_LARGE_FETCH);

        if (f == INVALID_HANDLE_VALUE)
            fail("FindFirstFile");

        do
            n++;
        while (FindNextFileW(f, &fd));

        FindClose(f);

        if (n != SMALL_COUNT + 2) {
            fprintf(stderr, "FSBENCH_ERROR: enumerated %d entries, expected %d\n", n, SMALL_COUNT + 2);
            exit(1);
        }
    }

    t.enumerate = (now_sec() - t0) / 5;

    t0 = now_sec();

    for (int i = 0; i < SMALL_COUNT; i++) {
        WIN32_FILE_ATTRIBUTE_DATA ad;

        small_name(p, MAX_PATH, dir, L"f", i);

        if (!GetFileAttributesExW(p, GetFileExInfoStandard, &ad) || ad.nFileSizeLow != SMALL_SIZE)
            fail("GetFileAttributesEx");
    }

    t.stat = now_sec() - t0;

    t0 = now_sec();

    for (int i = 0; i < SMALL_COUNT; i++) {
        DWORD r = 0;

        small_name(p, MAX_PATH, dir, L"f", i);

        HANDLE h = CreateFileW(p, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);

        if (h == INVALID_HANDLE_VALUE)
            fail("small open");

        if (!ReadFile(h, aligned, SMALL_SIZE, &r, NULL) || r != SMALL_SIZE)
            fail("small read");

        CloseHandle(h);

        if (memcmp(aligned, data, SMALL_SIZE)) {
            fprintf(stderr, "FSBENCH_ERROR: %ls reads back wrong\n", p);
            exit(1);
        }
    }

    t.read = now_sec() - t0;

    t0 = now_sec();

    for (int i = 0; i < SMALL_COUNT; i++) {
        small_name(p, MAX_PATH, dir, L"f", i);
        small_name(q, MAX_PATH, dir, L"r", i);

        if (!MoveFileExW(p, q, 0))
            fail("rename");
    }

    t.rename = now_sec() - t0;

    t0 = now_sec();

    for (int i = 0; i < SMALL_COUNT; i++) {
        small_name(p, MAX_PATH, dir, L"r", i);

        if (!DeleteFileW(p))
            fail("small delete");
    }

    t.del = now_sec() - t0;

    RemoveDirectoryW(dir);
    VirtualFree(aligned, 0, MEM_RELEASE);

    return t;
}

static int cmp_double(const void* a, const void* b) {
    double x = *(const double*)a, y = *(const double*)b;

    return (x > y) - (x < y);
}

static double median(double* v, int n) {
    qsort(v, (size_t)n, sizeof(double), cmp_double);

    return n % 2 ? v[n / 2] : (v[n / 2 - 1] + v[n / 2]) / 2;
}

enum {
    SEQ_W, SEQ_R, RR1, RR32, RW1, RW32, BUF_W, BUF_R,
    SM_CREATE, SM_ENUM, SM_STAT, SM_READ, SM_RENAME, SM_DEL, N_METRICS
};

static int one_phase(const wchar_t* dir, const wchar_t* phase) {
    static uint8_t data[SMALL_SIZE];
    wchar_t p[MAX_PATH], q[MAX_PATH];
    uint8_t* aligned = VirtualAlloc(NULL, SMALL_SIZE, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    double t0 = now_sec();
    int n = 0;

    fill_pattern(data, sizeof(data), 0xA1B2C3D4E5F60718ull);

    if (!wcscmp(phase, L"create")) {
        CreateDirectoryW(dir, NULL);

        for (int i = 0; i < SMALL_COUNT; i++, n++) {
            DWORD w = 0;

            small_name(p, MAX_PATH, dir, L"f", i);

            HANDLE h = CreateFileW(p, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, NULL);

            if (h == INVALID_HANDLE_VALUE || !WriteFile(h, data, SMALL_SIZE, &w, NULL))
                fail("create");

            CloseHandle(h);
        }
    } else if (!wcscmp(phase, L"enum")) {
        for (int pass = 0; pass < 20; pass++) {
            WIN32_FIND_DATAW fd;

            _snwprintf(p, MAX_PATH, L"%ls\\*", dir);

            HANDLE f = FindFirstFileExW(p, FindExInfoBasic, &fd, FindExSearchNameMatch, NULL,
                                        FIND_FIRST_EX_LARGE_FETCH);

            if (f == INVALID_HANDLE_VALUE)
                fail("FindFirstFile");

            do
                n++;
            while (FindNextFileW(f, &fd));

            FindClose(f);
        }
    } else if (!wcscmp(phase, L"stat")) {
        for (int pass = 0; pass < 5; pass++)
            for (int i = 0; i < SMALL_COUNT; i++, n++) {
                WIN32_FILE_ATTRIBUTE_DATA ad;

                small_name(p, MAX_PATH, dir, L"f", i);

                if (!GetFileAttributesExW(p, GetFileExInfoStandard, &ad))
                    fail("GetFileAttributesEx");
            }
    } else if (!wcscmp(phase, L"read")) {
        for (int i = 0; i < SMALL_COUNT; i++, n++) {
            DWORD r = 0;

            small_name(p, MAX_PATH, dir, L"f", i);

            HANDLE h = CreateFileW(p, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);

            if (h == INVALID_HANDLE_VALUE || !ReadFile(h, aligned, SMALL_SIZE, &r, NULL))
                fail("read");

            CloseHandle(h);
        }
    } else if (!wcscmp(phase, L"rename")) {
        for (int i = 0; i < SMALL_COUNT; i++, n++) {
            small_name(p, MAX_PATH, dir, L"f", i);
            small_name(q, MAX_PATH, dir, L"r", i);

            if (!MoveFileExW(p, q, 0) || !MoveFileExW(q, p, 0))
                fail("rename");
        }
    } else if (!wcscmp(phase, L"delete")) {
        for (int i = 0; i < SMALL_COUNT; i++, n++) {
            small_name(p, MAX_PATH, dir, L"f", i);

            if (!DeleteFileW(p))
                fail("delete");
        }

        RemoveDirectoryW(dir);
    } else {
        fprintf(stderr, "unknown phase %ls\n", phase);

        return 2;
    }

    double dt = now_sec() - t0;

    printf("RESULT phase=%ls ops=%d seconds=%.3f per_second=%.1f\n", phase, n, dt, n / dt);
    VirtualFree(aligned, 0, MEM_RELEASE);

    return 0;
}

int wmain(int argc, wchar_t** argv) {
    static const char* names[N_METRICS] = {"seq_w_direct", "seq_r_direct", "rr1_iops", "rr32_iops", "rw1_iops",
                                           "rw32_iops", "buf_seq_w", "buf_seq_r", "sm_create", "sm_enum",
                                           "sm_stat", "sm_read", "sm_rename", "sm_del"};

    double v[N_METRICS][MAX_RUNS];
    wchar_t big[MAX_PATH], dir[MAX_PATH];
    int runs = argc > 2 ? _wtoi(argv[2]) : 3;
    const uint64_t mib = LARGE_BYTES >> 20;
    uint8_t* buf;

    if (argc < 2) {
        fprintf(stderr, "usage: fsbench <dir> [runs]\n");

        return 2;
    }

    if (runs < 1 || runs > MAX_RUNS)
        runs = 3;

    _snwprintf(big, MAX_PATH, L"%ls\\fsbench_large.bin", argv[1]);
    _snwprintf(dir, MAX_PATH, L"%ls\\fsbench_small", argv[1]);

    if (argc > 3)
        return one_phase(dir, argv[3]);

    buf = malloc(SEQ_BLK);

    fill_pattern(buf, SEQ_BLK, 0x55AA55AA11223344ull);

    for (int r = 0; r < runs; r++) {
        DeleteFileW(big);
        make_large(big);

        v[SEQ_W][r] = mib / run_direct(big, SEQ_BLK, 8, LARGE_BYTES / SEQ_BLK, 1, 0, 0x12345678);
        v[SEQ_R][r] = mib / run_direct(big, SEQ_BLK, 8, LARGE_BYTES / SEQ_BLK, 0, 0, 0x12345678);
        v[RR1][r] = 8000 / run_direct(big, RND_BLK, 1, 8000, 0, 1, 0xDEADBEEF87654321ull + r);
        v[RR32][r] = 24000 / run_direct(big, RND_BLK, 32, 24000, 0, 1, 0xDEADBEEF87654321ull + r);
        v[RW1][r] = 4000 / run_direct(big, RND_BLK, 1, 4000, 1, 1, 0xCAFEBABE12345678ull + r);
        v[RW32][r] = 16000 / run_direct(big, RND_BLK, 32, 16000, 1, 1, 0xCAFEBABE12345678ull + r);

        check_stamps(big);

        if (!DeleteFileW(big))
            fail("DeleteFile");

        v[BUF_W][r] = mib / buffered_write(big, buf);
        v[BUF_R][r] = mib / buffered_read(big, buf);

        if (!DeleteFileW(big))
            fail("DeleteFile");

        small_times t = small_files(dir);
        v[SM_CREATE][r] = SMALL_COUNT / t.create;
        v[SM_ENUM][r] = SMALL_COUNT / t.enumerate;
        v[SM_STAT][r] = SMALL_COUNT / t.stat;
        v[SM_READ][r] = SMALL_COUNT / t.read;
        v[SM_RENAME][r] = SMALL_COUNT / t.rename;
        v[SM_DEL][r] = SMALL_COUNT / t.del;

        fprintf(stderr, "run %d:", r + 1);

        for (int m = 0; m < N_METRICS; m++)
            fprintf(stderr, " %s=%.0f", names[m], v[m][r]);

        fprintf(stderr, "\n");
    }

    printf("RESULT runs=%d", runs);

    for (int m = 0; m < N_METRICS; m++)
        printf(" %s=%.1f", names[m], median(v[m], runs));

    printf("\n");
    free(buf);

    return 0;
}
