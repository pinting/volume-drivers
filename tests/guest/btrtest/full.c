// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests volumes that become full (tests B6 and B10).

#include "btrtest.h"

int run_fill(int argc, wchar_t** argv) {
    const wchar_t* path = argv[0];
    const DWORD sz = 1 << 20;
    uint8_t* buf = malloc(sz);
    HANDLE h = open_path(path, GENERIC_WRITE, CREATE_ALWAYS);
    unsigned long long total = 0;
    DWORD ret, err = 0;

    for (;; total += ret) {
        for (DWORD i = 0; i < sz; i++) // this can't be compressed
            buf[i] = (uint8_t)(rand() >> 4);

        if (!WriteFile(h, buf, sz, &ret, NULL)) {
            err = GetLastError();

            break;
        }

        // This is larger than any of the test volumes, so writes must be getting lost without an
        // error.
        if (total > 8ULL << 30)
            break;
    }

    CloseHandle(h);
    printf("FILL bytes=%llu error=%lu\n%s\n", total, (unsigned long)err, err == ERROR_DISK_FULL ? "FILL_OK"
           : "FILL_FAIL");

    return 0;
}

#define WRITERS 4
#define FILES 512
#define MIB (1u << 20)
#define FILE_MIB 48
#define DELETED ((uint32_t)-1)

typedef struct {
    int id;
    int files;
    uint32_t sizes[FILES]; // size of each file in MiB, or DELETED
    DWORD error;
    uint8_t* buf;
    uint8_t* read_buf;
} writer;

static const wchar_t* dir;
// Fill half of every MiB with zeroes. This can be compressed, so compressed files stay that way.
static bool half_zeros;
static writer writers[WRITERS];

static void make_path(wchar_t* out, const writer* w, int i) {
    swprintf(out, MAX_PATH, L"%ls\\f%d_%d.bin", dir, w->id, i);
}

static void fill_mib(const writer* w, int i, uint32_t mib) {
    uint64_t state = 0x9E3779B97F4A7C15ULL ^ ((uint64_t)w->id << 48) ^ ((uint64_t)i << 32) ^ mib;
    uint32_t zeros = half_zeros ? MIB / 2 : 0;

    draw(&state);
    memset(w->buf, 0, zeros);
    draw_bytes(&state, w->buf + zeros, MIB - zeros);
}

static bool write_file(writer* w, HANDLE h, int i) {
    for (uint32_t mib = 0; mib < FILE_MIB; mib++) {
        DWORD done;

        fill_mib(w, i, mib);

        if (!WriteFile(h, w->buf, MIB, &done, NULL) || done != MIB) {
            w->error = GetLastError();

            return false;
        }

        w->sizes[i]++;
    }

    return true;
}

// Everything that was written has to be kept, so flushing mustn't fail at this point.
static void flush_when_full(writer* w, HANDLE h, const wchar_t* path) {
    IO_STATUS_BLOCK iosb;
    NTSTATUS status = NtFlushBuffersFile(h, &iosb);

    if (status >= 0)
        return;

    fprintf(stderr, "FULLSTRESS FAIL: %ls: flush after the volume was full: %08lx\n", path, (unsigned long)status);

    w->error = 1;
}

static DWORD WINAPI run_writer(void* p) {
    writer* w = p;

    while (w->files < FILES) {
        int i = w->files;
        wchar_t path[MAX_PATH];
        bool written;
        HANDLE h;

        make_path(path, w, i);

        h = CreateFileW(path, GENERIC_WRITE, SHARE_ALL, NULL, CREATE_NEW, 0, NULL);

        if (h == INVALID_HANDLE_VALUE) {
            w->error = GetLastError();

            return 0;
        }

        w->files++;
        w->sizes[i] = 0;
        written = write_file(w, h, i);

        if (!written)
            flush_when_full(w, h, path);

        CloseHandle(h);

        if (!written)
            return 0;
    }

    return 0;
}

static void describe_difference(const writer* w, const wchar_t* path, uint32_t mib, uint32_t size, DWORD got) {
    DWORD error = GetLastError();
    uint32_t first = MIB, last = 0, zeros = 0;

    for (uint32_t i = 0; i < MIB; i++) {
        if (w->read_buf[i] == w->buf[i])
            continue;

        first = min(first, i);
        last = i;
        zeros += !w->read_buf[i];
    }

    fprintf(stderr,
            "FULLSTRESS FAIL: %ls: MiB %lu of %lu differs (error %lu, got %lu): bytes %lu-%lu, %lu of them zeros\n",
            path, (unsigned long)mib, (unsigned long)size, error, got, (unsigned long)first, (unsigned long)last,
            (unsigned long)zeros);
}

static bool check_contents(writer* w, int i, HANDLE h, const wchar_t* path) {
    const uint32_t mib_count = w->sizes[i];
    LARGE_INTEGER size;

    if (!GetFileSizeEx(h, &size)) {
        fprintf(stderr, "FULLSTRESS FAIL: %ls: no size: error %lu\n", path, GetLastError());

        return false;
    }

    // a write that failed might have been partially done
    if ((uint64_t)size.QuadPart < (uint64_t)mib_count * MIB ||
        (uint64_t)size.QuadPart > (uint64_t)(mib_count + 1) * MIB) {
        fprintf(stderr, "FULLSTRESS FAIL: %ls: %lld bytes, %lu MiB written\n", path, (long long)size.QuadPart,
                (unsigned long)mib_count);

        return false;
    }

    for (uint32_t mib = 0; mib < mib_count; mib++) {
        DWORD got;

        fill_mib(w, i, mib);

        if (!read_at(h, (uint64_t)mib * MIB, w->read_buf, MIB, &got) || got != MIB ||
            memcmp(w->buf, w->read_buf, MIB)) {
            describe_difference(w, path, mib, mib_count, got);

            return false;
        }
    }

    return true;
}

static bool check_file(writer* w, int i) {
    wchar_t path[MAX_PATH];
    bool right;
    HANDLE h;

    make_path(path, w, i);

    h = CreateFileW(path, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    if (h == INVALID_HANDLE_VALUE) {
        fprintf(stderr, "FULLSTRESS FAIL: %ls: can't open: error %lu\n", path, GetLastError());

        return false;
    }

    right = check_contents(w, i, h, path);

    CloseHandle(h);

    return right;
}

static bool check_writer(writer* w, int round, unsigned long long* held) {
    if (w->error != ERROR_DISK_FULL) {
        fprintf(stderr, "FULLSTRESS FAIL: round %d, writer %d stopped with error %lu, not \"disk full\"\n", round,
                w->id, w->error);

        return false;
    }

    for (int i = 0; i < w->files; i++) {
        if (w->sizes[i] == DELETED)
            continue;

        if (!check_file(w, i))
            return false;

        *held += w->sizes[i];
    }

    return true;
}

static bool run_round(int round) {
    HANDLE threads[WRITERS];
    unsigned long long held = 0;

    for (int i = 0; i < WRITERS; i++) {
        writers[i].error = 0;
        threads[i] = CreateThread(NULL, 0, run_writer, &writers[i], 0, NULL);
    }

    WaitForMultipleObjects(WRITERS, threads, TRUE, INFINITE);

    for (int i = 0; i < WRITERS; i++) {
        CloseHandle(threads[i]);

        if (!check_writer(&writers[i], round, &held))
            return false;
    }

    printf("FULLSTRESS round %d: %llu MiB held\n", round, held);

    return true;
}

static bool delete_every_other(writer* w) {
    for (int i = 0; i < w->files; i += 2) {
        wchar_t path[MAX_PATH];

        make_path(path, w, i);

        if (!DeleteFileW(path)) {
            fprintf(stderr, "FULLSTRESS FAIL: %ls: delete: error %lu\n", path, GetLastError());

            return false;
        }

        w->sizes[i] = DELETED;
    }

    return true;
}

int run_fullstress(int argc, wchar_t** argv) {
    dir = argv[0];
    half_zeros = argc >= 2 && !wcscmp(argv[1], L"half");

    for (int i = 0; i < WRITERS; i++) {
        writers[i].id = i;
        writers[i].buf = malloc(MIB);
        writers[i].read_buf = malloc(MIB);

        if (!writers[i].buf || !writers[i].read_buf)
            die("memory");
    }

    if (!run_round(1))
        return 2;

    for (int i = 0; i < WRITERS; i++)
        if (!delete_every_other(&writers[i]))
            return 2;

    if (!run_round(2))
        return 2;

    printf("FULLSTRESS_OK\n");

    return 0;
}
