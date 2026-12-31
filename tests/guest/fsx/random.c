// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Does random operations on a file and compares it with a model.

#include "fsx.h"
#include "../rng.h"

#define ALIGN 4096
#define OP_COUNT 11

static const char* const op_names[OP_COUNT] = {
    "write", "read", "dwrite", "dread", "wtwrite", "truncate", "mapwrite", "mapread", "flush", "reopen", "zero"
};

// in the same order as op_names
typedef enum { WRITE, READ, DWRITE, DREAD, WTWRITE, TRUNCATE, MAPWRITE, MAPREAD, FLUSH, REOPEN, ZERO } op_kind;

typedef struct {
    op_kind op;
    uint64_t off, len, size_after;
} logged_op;

static logged_op history[64];
static unsigned long done_count;

static void log_op(op_kind op, uint64_t off, uint64_t len, uint64_t size_after) {
    logged_op* l = &history[done_count % 64];
    l->op = op;
    l->off = off;
    l->len = len;
    l->size_after = size_after;
    done_count++;
}

static void dump_history(void) {
    unsigned long i, start = done_count > 64 ? done_count - 64 : 0;

    for (i = start; i < done_count; i++) {
        logged_op* l = &history[i % 64];

        printf("  #%lu %-8s off=%llu len=%llu size=%llu\n", i, op_names[l->op], (unsigned long long)l->off,
               (unsigned long long)l->len, (unsigned long long)l->size_after);
    }
}

static HANDLE hb, hd, hw; // buffered, unbuffered and write-through

// After a mismatch, prints what's there if we read it again, and what's on the disk.
static void read_again(uint64_t off) {
    uint64_t sector = off & ~(uint64_t)(ALIGN - 1);
    uint8_t* page = VirtualAlloc(NULL, ALIGN, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    size_t n;

    if (!page)
        return;

    n = read_at(hb, sector, page, ALIGN, "reading again");
    printf("  read again through the cache: %02x (%llu bytes)\n", page[off - sector], (unsigned long long)n);
    n = read_at(hd, sector, page, ALIGN, "reading again unbuffered");
    printf("  read again unbuffered: %02x (%llu bytes)\n", page[off - sector], (unsigned long long)n);
}

static void check(const uint8_t* model, const uint8_t* got, uint64_t off, size_t len, const char* how) {
    size_t i;

    if (!memcmp(model + off, got, len))
        return;

    for (i = 0; i < len && model[off + i] == got[i]; i++) {
    }

    printf("MISMATCH (%s) at file offset %llu (region %llu+%llu): expected %02x, got %02x\n", how,
           (unsigned long long)(off + i), (unsigned long long)off, (unsigned long long)len, model[off + i], got[i]);

    for (size_t end = i; end <= len; end++) {
        if (end == len || model[off + end] == got[end]) {
            printf("  wrong up to %llu at least\n", (unsigned long long)(off + end));
            break;
        }
    }

    OVERLAPPED asks = { .Offset = 0, .OffsetHigh = 0x70 }; // makes a debug build of the driver print what it did
    void* page = VirtualAlloc(NULL, ALIGN, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    DWORD none;

    ReadFile(hd, page, ALIGN, &none, &asks);
    read_again(off + i);
    dump_history();
    exit(1);
}

static void open_handles(const wchar_t* path, DWORD disp) {
    DWORD share = SHARE_ALL;

    hb = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, share, NULL, disp, FILE_ATTRIBUTE_NORMAL, NULL);

    if (hb == INVALID_HANDLE_VALUE)
        die("open buffered");

    hd = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, share, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);

    if (hd == INVALID_HANDLE_VALUE)
        die("open unbuffered");

    hw = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, share, NULL, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH, NULL);

    if (hw == INVALID_HANDLE_VALUE)
        die("open write-through");
}

static void close_handles(void) {
    CloseHandle(hb);
    CloseHandle(hd);
    CloseHandle(hw);
}

// Generates the data to be written, which is either random or compressible.
static void fill(uint64_t seed, uint64_t stream, uint8_t* out, size_t len, bool compressible) {
    make_bytes(seed, stream, out, len);

    for (size_t k = 0; compressible && k < len; k++)
        out[k] = (uint8_t)(k % 64 ? 'a' + (stream & 15) : out[k]);
}

// The expected contents of the file, and state shared by the operations.
static struct {
    uint64_t seed;
    rng_t rng;
    uint8_t* model;
    uint8_t* buf;
    uint64_t size, maxsize, maxwrite;
    bool compressible; // whether the next write uses compressible data
    bool no_zeroing; // the filesystem doesn't support FSCTL_SET_ZERO_DATA
    bool cuts; // mostly do cached writes, change the size, and read the whole file
    bool unmapped; // never map the file for writing
    bool on_ntfs; // leave out what NTFS itself gets wrong, see run_fsx_ntfs
} x;

// The range of an operation, for the history.
typedef struct {
    uint64_t off, len;
} span;

static uint64_t below(uint64_t n) {
    return rng_next(&x.rng) % n;
}

// Generates new data for a range of the model, and copies it to buf.
static void new_data(span at) {
    fill(x.seed, rng_next(&x.rng), x.buf, (size_t)at.len, x.compressible);
    memcpy(x.model + at.off, x.buf, (size_t)at.len);
}

static void write_op(HANDLE h, span at, const char* what) {
    new_data(at);
    write_at(h, at.off, x.buf, (size_t)at.len, what);

    if (at.off + at.len > x.size)
        x.size = at.off + at.len;
}

// Reads using a handle, which has to return exactly what the file contains in this range.
static void read_op(HANDLE h, span at, const char* what) {
    size_t want = (size_t)(at.off + at.len > x.size ? x.size - at.off : at.len);
    size_t got = read_at(h, at.off, x.buf, (size_t)at.len, what);

    if (got != want) {
        printf("SHORT READ (%s) at %llu+%llu: %llu bytes, file size %llu\n", what, (unsigned long long)at.off,
               (unsigned long long)at.len, (unsigned long long)got, (unsigned long long)x.size);

        dump_history();
            exit(1);
    }

    check(x.model, x.buf, at.off, got, what);
}

// Reads or writes the file using a mapping of the whole file.
static void mapped_op(span at, bool write) {
    HANDLE m = CreateFileMappingW(hb, NULL, write ? PAGE_READWRITE : PAGE_READONLY, 0, 0, NULL);
    uint8_t* v = m ? MapViewOfFile(m, write ? FILE_MAP_WRITE : FILE_MAP_READ, 0, 0, 0) : NULL;

    if (!v)
        die(write ? "mapping for a write" : "mapping for a read");

    if (write) {
        new_data(at);
        memcpy(v + at.off, x.buf, (size_t)at.len);

        if ((rng_next(&x.rng) & 1) || x.on_ntfs)
            FlushViewOfFile(v, 0);
    } else
        check(x.model, v + at.off, at.off, (size_t)at.len, "mapped read");

    UnmapViewOfFile(v);
    CloseHandle(m);
}

static void truncate_op(uint64_t size) {
    set_size(hb, size, "truncate");

    if (size > x.size)
        memset(x.model + x.size, 0, (size_t)(size - x.size));
    else
        memset(x.model + size, 0, (size_t)(x.maxsize - size));

    x.size = size;
}

static void zero_op(span at) {
    FILE_ZERO_DATA_INFORMATION z = { .FileOffset.QuadPart = (LONGLONG)at.off,
                                     .BeyondFinalZero.QuadPart = (LONGLONG)(at.off + at.len) };

    DWORD ret;

    memset(x.model + at.off, 0, (size_t)at.len);

    if (!x.no_zeroing && !DeviceIoControl(hb, FSCTL_SET_ZERO_DATA, &z, sizeof(z), NULL, 0, &ret, NULL)) {
        if (GetLastError() != ERROR_INVALID_FUNCTION)
            die("FSCTL_SET_ZERO_DATA");

        // exFAT and FAT don't implement this, so write zeroes instead
        printf("FSCTL_SET_ZERO_DATA not supported; zeroing by writes\n");

        x.no_zeroing = true;
    }

    if (x.no_zeroing)
        write_at(hb, at.off, x.model + at.off, (size_t)at.len, "zero write");
}

// Leaves out pages that the range only has a part of, other than the file's last one.
static span whole_pages(span at) {
    uint64_t start = (at.off + ALIGN - 1) / ALIGN * ALIGN, end = at.off + at.len;

    if (end < x.size)
        end = end / ALIGN * ALIGN;

    return start < end ? (span){ start, end - start } : (span){ at.off, 0 };
}

// Chooses a range within the file of up to max bytes.
static span inside(uint64_t max) {
    span at;

    at.off = below(x.size);
    at.len = 1 + below(x.size - at.off < max ? x.size - at.off : max);

    return at;
}

// Chooses a range for a write, in multiples of align. This can go beyond the end of the file.
static span anywhere(uint64_t align) {
    span at;

    at.len = align * (1 + below(x.maxwrite / align));
    at.off = align * below((x.maxsize - at.len) / align);

    return at;
}

// Does an operation and returns its range.
static span do_op(op_kind op, const wchar_t* path) {
    span at = { 0, 0 };

    switch (op) {
        case WRITE:
        case WTWRITE:
            at = anywhere(1);

            write_op(op == WRITE ? hb : hw, at, op_names[op]);

            break;
        case DWRITE: // unbuffered, so has to be aligned to sectors
            at = anywhere(ALIGN);

            write_op(hd, at, op_names[op]);

            break;
        case READ:
            at = x.cuts && below(2) ? (span){ 0, x.size } : inside(x.size);

            read_op(hb, at, "buffered read");

            break;
        case DREAD:
            at.off = ALIGN * below((x.size + ALIGN - 1) / ALIGN);
            at.len = ALIGN * (1 + below(16));

            read_op(hd, at, "unbuffered read");

            break;
        case MAPREAD:
            at = inside(x.size);

            mapped_op(at, false);

            break;
        case MAPWRITE:
            at = inside(65536);

            mapped_op(at, true);

            break;
        case TRUNCATE:
            at.off = at.len = below(x.maxsize);

            truncate_op(at.len);

            break;
        case ZERO:
            at = inside(x.size);

            if (x.on_ntfs)
                at = whole_pages(at);

            zero_op(at);

            break;
        case FLUSH:
            if (!FlushFileBuffers(hb))
                die("FlushFileBuffers");

            break;
        case REOPEN:
            close_handles();
            open_handles(path, OPEN_EXISTING);

            break;
    }

    return at;
}

static op_kind choose_op(void) {
    static const op_kind when_cutting[] = { WRITE, WRITE, WRITE, WTWRITE, TRUNCATE, TRUNCATE, READ, READ, MAPREAD, REOPEN, FLUSH, DWRITE };

    return x.cuts ? when_cutting[below(ARRAYSIZE(when_cutting))] : (op_kind)below(OP_COUNT);
}

static void run_op(const wchar_t* path) {
    op_kind op = choose_op();

    if (op == MAPWRITE && x.unmapped)
        op = DWRITE;

    bool needs_data = op == READ || op == MAPREAD || op == DREAD || op == MAPWRITE || op == ZERO;
    span at;

    if (needs_data && x.size == 0)
        return;

    at = do_op(op, path);

    log_op(op, at.off, at.len, x.size);

    if (get_size(hb) == x.size)
        return;

    printf("SIZE MISMATCH after %s: file %llu, model %llu\n", op_names[op], (unsigned long long)get_size(hb),
           (unsigned long long)x.size);

    dump_history();
    exit(1);
}

static void save_model(const wchar_t* path) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("create model file");

    write_all(h, x.model, (size_t)x.size, "write model");
    CloseHandle(h);
}

static void prepare(uint64_t seed, uint64_t maxsize) {
    on_failure = dump_history;
    x.seed = seed;
    x.maxsize = maxsize & ~(uint64_t)(ALIGN - 1);
    x.maxwrite = min(x.maxsize / 2, 65536);

    if (x.maxwrite < ALIGN)
        die("the size is too small");

    x.model = calloc(1, (size_t)x.maxsize + ALIGN);
    x.buf = VirtualAlloc(NULL, (size_t)x.maxsize + 16 * ALIGN, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    if (!x.model || !x.buf)
        die("alloc");

    rng_init(&x.rng, seed, 0xf5f5);
}

int run_fsx(int argc, wchar_t** argv) {
    const wchar_t* path = argv[0];
    unsigned long ops = wcstoul(argv[2], NULL, 10);

    prepare(_wcstoui64(argv[1], NULL, 10), _wcstoui64(argv[3], NULL, 10));
    open_handles(path, CREATE_ALWAYS);

    for (unsigned long i = 0; i < ops; i++) {
        x.compressible = i & 1;

        run_op(path);
    }

    // Read everything again, both buffered and unbuffered (up to the last whole sector).
    read_op(hb, (span){ 0, x.size }, "final buffered read");
    read_op(hd, (span){ 0, (x.size + ALIGN - 1) & ~(uint64_t)(ALIGN - 1) }, "final unbuffered read");

    if (!FlushFileBuffers(hb))
        die("final flush");

    close_handles();
    save_model(argv[4]);
    printf("FSX_OK ops=%lu size=%llu\n", ops, (unsigned long long)x.size);

    return 0;
}

// This is for NTFS, which loses data in two cases, also on a Windows without our drivers:
//
// - A program writes through a mapping beyond the last byte that has been written in another way
//   (the "valid data length") and doesn't flush it. This made 18 out of 33 seeds fail for files of
//   12 KiB. So we flush after each of these writes.
// - Data is written past the cache, and then FSCTL_SET_ZERO_DATA zeroes a part of the same page.
//   NTFS can still have the page in the cache with its old contents, and the rest of it is then
//   changed back to these. So we only zero whole pages.
int run_fsx_ntfs(int argc, wchar_t** argv) {
    x.on_ntfs = true;

    return run_fsx(argc, argv);
}

// Checks that anything beyond the end of a file doesn't reappear once the file has been extended.
int run_fsx_cuts(int argc, wchar_t** argv) {
    x.cuts = true;

    return run_fsx(argc, argv);
}

// Once a file has been mapped for writing, a driver might treat it with more care for as long as it's in use.
int run_fsx_unmapped(int argc, wchar_t** argv) {
    x.unmapped = true;

    return run_fsx(argc, argv);
}
