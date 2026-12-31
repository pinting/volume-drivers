// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Writes to existing files and forces each write to the disk (tests B36, B38 and F46). Every write that
// has been acknowledged must survive a power cut. Some of the writes zero a range with
// FSCTL_SET_ZERO_DATA, on a write-through handle.
//
//   forced prepare DIR SEED          creates the files
//   forced run DIR SEED ACK          writes to each file in its own thread, forcing each write to the
//                                    disk in one of several ways, and then writes its number to ACK
//   forced check DIR SEED N0 N1 ...  checks that each file has at least its first N writes. Any part
//                                    of the file can also have the data of a later write.
//
// Now and then there are thousands of small writes all over the file, of which only the last one is
// forced, as when a database writes a checkpoint. The last file is only written without the cache. There
// up to 8 of these writes are in progress at once, and some places are read while they're being written.
//
// The writes are determined by the seed. Files consist of units of 512 bytes, each of which contains
// the number of the write that it's from.

#define _CRT_SECURE_NO_WARNINGS
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <windows.h>
#include <winioctl.h>
#include "ring.h"

#define FILES 4
#define UNCACHED_FILE 3
#define UNIT 512u
#define MAX_UNITS (24u << 11) // 24 MB
#define FIRST_UNITS (12u << 11)
#define MAX_OP 512u // units: 256 KB
#define DEPTH 8
#define MAX_BURST 3500u // writes before one that is forced
#define AHEAD 8000 // maximum number of writes after the last acknowledged one, has to be more than MAX_BURST

typedef struct {
    uint64_t state;
} rng;

static uint64_t next(rng* r) {
    uint64_t z = (r->state += 0x9e3779b97f4a7c15ull);
    z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9ull;
    z = (z ^ (z >> 27)) * 0x94d049bb133111ebull;
    return z ^ (z >> 31);
}

enum { FLUSH, THROUGH, UNCACHED, OTHER_HANDLE, RING, WAYS };

typedef struct {
    uint32_t start, count; // units
    uint32_t cut; // if not 0, truncate the file to this number of units instead
    int way;
    int zero; // zero the range instead of writing to it
    int rename; // rename the file and back before the write
    int force;
} op;

typedef struct {
    int file;
    rng r;
    uint32_t size; // units
    uint32_t burst; // number of writes left before the next one is forced
    int burst_way;
} plan;

static plan new_plan(uint64_t seed, int file) {
    plan p = { file, { seed * 31 + (uint64_t)file }, FIRST_UNITS, 0, FLUSH };
    return p;
}

static op next_op(plan* p) {
    op o = { 0 };
    uint64_t kind = next(&p->r) % 1000, a = next(&p->r), b = next(&p->r);

    o.way = (int)(next(&p->r) % WAYS);
    o.force = 1;

    if (p->file == UNCACHED_FILE)
        o.way = UNCACHED;

    if (p->burst > 0) {
        o.way = p->burst_way;
        o.count = 8;
        o.start = (uint32_t)(a % (p->size - o.count)) & ~7u;
        o.force = --p->burst == 0;
        return o;
    }

    if (kind >= 995) {
        p->burst = 500 + (uint32_t)(a % (MAX_BURST - 500));
        p->burst_way = p->file == UNCACHED_FILE || b % 2 != 0 ? UNCACHED : FLUSH;
    }

    if (kind < 3 && p->size > 4096) {
        o.cut = p->size - 1 - (uint32_t)(a % 2048);
        p->size = o.cut;
        return o;
    }

    o.rename = kind < 6;
    o.count = b % 4 != 0 ? 8 : 1 + (uint32_t)(b / 4 % (b % 32 == 0 ? MAX_OP : 64));

    if (kind < 80 && p->size + MAX_OP + 512 < MAX_UNITS) // at the end, or slightly beyond it
        o.start = p->size + (kind < 20 ? (uint32_t)(a % 512) : 0);
    else
        o.start = (uint32_t)(a % (p->size - o.count));

    if (o.way == UNCACHED || o.way == RING || b % 3 != 0) { // use whole disk sectors (4 KB)
        o.start &= ~7u;
        o.count = (o.count + 7) & ~7u;
    }

    if (o.start + o.count > p->size)
        p->size = o.start + o.count;

    o.zero = kind >= 80 && kind < 110;

    return o;
}

static void fill(uint8_t* p, int file, uint32_t unit, uint32_t number) {
    rng r = { ((uint64_t)number << 32 | unit) * 7 + (uint64_t)file };
    uint64_t* w = (uint64_t*)p;

    w[0] = (uint64_t)number << 32 | unit;

    for (unsigned i = 1; i < UNIT / 8; i++) {
        w[i] = next(&r);
    }
}

static void die(const char* what, int file, uint32_t number) {
    printf("file %d, write %u: %s: error %lu\n", file, number, what, GetLastError());
    fflush(stdout);
    ExitProcess(1);
}

static const char* dir;
static uint64_t seed;
static volatile LONG acked[FILES];
static HANDLE ack_file;
static CRITICAL_SECTION ack_lock;

static HANDLE try_open(int file, const char* ending, DWORD flags, DWORD how) {
    char path[300];

    sprintf(path, "%s\\w%d.%s", dir, file, ending);

    return CreateFileA(path, GENERIC_READ | GENERIC_WRITE | DELETE, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, how, flags, NULL);
}

static HANDLE open_file(int file, DWORD flags, DWORD how) {
    HANDLE h = try_open(file, "bin", flags, how);

    if (h == INVALID_HANDLE_VALUE)
        die("opening", file, 0);

    return h;
}

static void note(int file, uint32_t number) {
    char text[200];
    DWORD n;
    LARGE_INTEGER zero = { 0 };

    EnterCriticalSection(&ack_lock);
    acked[file] = (LONG)number;
    n = (DWORD)sprintf(text, "%-10ld %-10ld %-10ld %-10ld\r\n", acked[0], acked[1], acked[2], acked[3]);
    SetFilePointerEx(ack_file, zero, NULL, FILE_BEGIN);
    WriteFile(ack_file, text, n, &n, NULL);
    LeaveCriticalSection(&ack_lock);
}

static void rename_there_and_back(int file) {
    char a[300], b[300];

    sprintf(a, "%s\\w%d.bin", dir, file);
    sprintf(b, "%s\\w%d.tmp", dir, file);

    if (!MoveFileA(a, b) || !MoveFileA(b, a))
        die("renaming", file, 0);
}

typedef struct {
    OVERLAPPED overlapped;
    uint8_t* data;
    uint32_t start, count, number; // count is 0 if this isn't in use
} request;

static void finish(HANDLE h, int file, request* r) {
    DWORD n;

    if (r->count == 0)
        return;

    if (!GetOverlappedResult(h, &r->overlapped, &n, TRUE) || n != r->count * UNIT)
        die("writing without waiting", file, r->number);

    r->count = 0;
}

static void finish_all(HANDLE h, int file, request* requests) {
    for (int i = 0; i < DEPTH; i++)
        finish(h, file, &requests[i]);
}

// Reads what might still be on its way to the disk. This can be the old or the new data.
static void read_early(int file, HANDLE h, uint8_t* data, uint32_t start, uint32_t number) {
    LARGE_INTEGER at = { .QuadPart = (int64_t)start * UNIT };
    uint8_t want[UNIT];
    DWORD n;

    if (!SetFilePointerEx(h, at, NULL, FILE_BEGIN) || !ReadFile(h, data, 8 * UNIT, &n, NULL) || n != 8 * UNIT)
        die("reading early", file, number);

    for (uint32_t i = 0; i < 8; i++) {
        uint64_t head = *(uint64_t*)(data + (i * UNIT));

        if (head == 0) // a hole
            continue;

        fill(want, file, (uint32_t)head, (uint32_t)(head >> 32));

        if ((uint32_t)head != start + i || (uint32_t)(head >> 32) > number || memcmp(want, data + (i * UNIT), UNIT)) {
            SetLastError(ERROR_CRC);
            die("found garbage reading early", file, number);
        }
    }
}

// Starts a write, after waiting for those that it overlaps, as they could otherwise be done in any order.
static void write_overlapped(int file, HANDLE h, HANDLE reader, request* requests, const op* o, uint32_t number) {
    request* r = &requests[number % DEPTH];

    for (int i = 0; i < DEPTH; i++) {
        if (&requests[i] == r || (requests[i].start < o->start + o->count && o->start < requests[i].start + requests[i].count))
            finish(h, file, &requests[i]);
    }

    for (uint32_t i = 0; i < o->count; i++)
        fill(r->data + (i * UNIT), file, o->start + i, number);

    r->start = o->start;
    r->count = o->count;
    r->number = number;
    r->overlapped.Offset = o->start * UNIT;

    if (!WriteFile(h, r->data, o->count * UNIT, NULL, &r->overlapped) && GetLastError() != ERROR_IO_PENDING)
        die("starting to write", file, number);

    if (number % 16 == 0)
        read_early(file, reader, requests[DEPTH].data, o->start, number);
}

static DWORD WINAPI __attribute__((noreturn)) writer(void* arg) {
    int file = (int)(intptr_t)arg;
    plan p = new_plan(seed, file);
    HANDLE cached = open_file(file, 0, OPEN_EXISTING), through = open_file(file, FILE_FLAG_WRITE_THROUGH, OPEN_EXISTING);
    HANDLE uncached = open_file(file, FILE_FLAG_NO_BUFFERING, OPEN_EXISTING);
    HANDLE overlapped = open_file(file, FILE_FLAG_NO_BUFFERING | FILE_FLAG_OVERLAPPED, OPEN_EXISTING);
    uint8_t* buf = VirtualAlloc(NULL, MAX_OP * UNIT + 8192, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    request requests[DEPTH + 1] = { 0 }; // the last one is only for reading
    io_ring ring;

    if (!open_ring(&ring))
        die("creating a ring", file, 0);

    for (int i = 0; i <= DEPTH; i++) {
        requests[i].data = VirtualAlloc(NULL, MAX_OP * UNIT, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
        requests[i].overlapped.hEvent = CreateEventA(NULL, TRUE, FALSE, NULL);
    }

    for (uint32_t number = 1;; number++) {
        int burst = p.burst > 0;
        op o = next_op(&p);
        LARGE_INTEGER at;
        DWORD n, len = o.count * UNIT;
        HANDLE h = o.way == THROUGH ? through : o.way == UNCACHED ? uncached : cached;

        if (o.cut) {
            at.QuadPart = (int64_t)o.cut * UNIT;

            if (!SetFilePointerEx(cached, at, NULL, FILE_BEGIN) || !SetEndOfFile(cached) || !FlushFileBuffers(cached))
                die("cutting", file, number);
        } else if (o.zero) {
            FILE_ZERO_DATA_INFORMATION range;

            range.FileOffset.QuadPart = (int64_t)o.start * UNIT;
            range.BeyondFinalZero.QuadPart = (int64_t)(o.start + o.count) * UNIT;

            if (!DeviceIoControl(through, FSCTL_SET_ZERO_DATA, &range, sizeof(range), NULL, 0, &n, NULL))
                die("zeroing", file, number);
        } else if (burst && file == UNCACHED_FILE) {
            write_overlapped(file, overlapped, uncached, requests, &o, number);

            if (o.force) {
                finish_all(overlapped, file, requests);

                if (!FlushFileBuffers(overlapped))
                    die("flushing", file, number);
            }
        } else {
            if (o.rename)
                rename_there_and_back(file);

            for (uint32_t i = 0; i < o.count; i++) {
                fill(buf + (i * UNIT), file, o.start + i, number);
            }

            at.QuadPart = (int64_t)o.start * UNIT;

            if (o.way == RING) {
                if (!ring_write(&ring, uncached, buf, len, (uint64_t)at.QuadPart, TRUE))
                    die("writing through a ring", file, number);
            } else if (!SetFilePointerEx(h, at, NULL, FILE_BEGIN) || !WriteFile(h, buf, len, &n, NULL) || n != len)
                die("writing", file, number);

            if (o.force && o.way != THROUGH && o.way != RING && !FlushFileBuffers(o.way == OTHER_HANDLE ? through : h))
                die("flushing", file, number);
        }

        if (o.force)
            note(file, number);
    }
}

static void prepare(void) {
    uint8_t* buf = malloc(2048 * UNIT);

    CreateDirectoryA(dir, NULL);

    for (int file = 0; file < FILES; file++) {
        HANDLE h = open_file(file, 0, CREATE_ALWAYS);

        for (uint32_t unit = 0; unit < FIRST_UNITS; unit += 2048) {
            DWORD n;

            for (uint32_t i = 0; i < 2048; i++) {
                fill(buf + (i * UNIT), file, unit + i, 0);
            }

            if (!WriteFile(h, buf, 2048 * UNIT, &n, NULL))
                die("writing", file, 0);
        }

        if (!FlushFileBuffers(h))
            die("flushing", file, 0);

        CloseHandle(h);
    }
}

#define NOTHING 0xffffffffu // unit that was never written or has been zeroed, which should contain zeroes

static void apply(const op* o, uint32_t number, uint32_t* units, uint32_t* size) {
    if (o->cut) {
        for (uint32_t i = o->cut; i < *size; i++) {
            units[i] = NOTHING;
        }

        *size = o->cut;
        return;
    }

    for (uint32_t i = 0; i < o->count; i++) {
        units[o->start + i] = o->zero ? NOTHING : number;
    }

    if (o->start + o->count > *size)
        *size = o->start + o->count;
}

// Whether the power could have been cut while the file had its other name. Its last write that we know of is
// done, so the next one has to be one that renames it.
static int could_be_renamed(int file, uint32_t done) {
    plan p = new_plan(seed, file);

    for (uint32_t number = 1; number <= done + 100; number++) {
        op o = next_op(&p);

        if (number > done && !o.cut)
            return o.rename;
    }

    return 0;
}

static int check(int file, uint32_t count) {
    uint32_t *units = malloc(MAX_UNITS * 4), *found = malloc(MAX_UNITS * 4), size = FIRST_UNITS, found_size, bad = 0, ahead = 0;
    uint8_t *good = calloc(MAX_UNITS, 1), *buf = malloc(2048 * UNIT), want[UNIT];
    HANDLE h = try_open(file, "tmp", 0, OPEN_EXISTING);
    LARGE_INTEGER bytes;
    plan p = new_plan(seed, file);
    int size_good = 0, renamed = h != INVALID_HANDLE_VALUE;

    if (!renamed)
        h = open_file(file, 0, OPEN_EXISTING);

    for (uint32_t i = 0; i < MAX_UNITS; i++) {
        units[i] = i < FIRST_UNITS ? 0 : NOTHING;
    }

    GetFileSizeEx(h, &bytes);
    found_size = (uint32_t)(bytes.QuadPart / UNIT);

    for (uint32_t unit = 0; unit < found_size; unit += 2048) {
        DWORD n;

        if (!ReadFile(h, buf, 2048 * UNIT, &n, NULL))
            die("reading", file, unit);

        for (uint32_t i = 0; i < n / UNIT; i++) {
            uint8_t* u = buf + (i * UNIT);
            uint64_t head = *(uint64_t*)u;

            if (head == 0 && u[8] == 0 && !memcmp(u, u + 8, UNIT - 8)) {
                found[unit + i] = NOTHING;
                continue;
            }

            fill(want, file, (uint32_t)head, (uint32_t)(head >> 32));

            if ((uint32_t)head != unit + i || memcmp(want, u, UNIT)) {
                if (bad++ < 5)
                    printf("file %d: unit %u is garbage\n", file, unit + i);

                good[unit + i] = 1; // already reported
            }

            found[unit + i] = (uint32_t)(head >> 32);
        }
    }

    for (uint32_t number = 1; number <= count; number++) {
        op o = next_op(&p);
        apply(&o, number, units, &size);
    }

    for (uint32_t i = 0; i < found_size; i++) {
        if (found[i] == units[i])
            good[i] = 1;
    }

    size_good = size == found_size;

    for (uint32_t number = count + 1; number <= count + AHEAD; number++) {
        op o = next_op(&p);
        uint32_t from = o.cut ? o.cut : min(o.start, size), to = o.cut ? size : o.start + o.count;

        apply(&o, number, units, &size);

        for (uint32_t i = from; i < to && i < found_size; i++) {
            if (!good[i] && found[i] == units[i]) {
                good[i] = 1;
                ahead = number;
            }
        }

        if (!size_good && size == found_size)
            size_good = 1;
    }

    for (uint32_t i = 0; i < found_size; i++) {
        if (!good[i] && bad++ < 5)
            printf("file %d: unit %u is of write %d, which isn't what it was after write %u or later\n", file, i, (int)found[i], count);
    }

    if (!size_good) {
        printf("file %d: %u units long, after write %u\n", file, found_size, count);
        bad++;
    }

    if (renamed && try_open(file, "bin", 0, OPEN_EXISTING) != INVALID_HANDLE_VALUE) {
        printf("file %d has both of its names\n", file);
        bad++;
    }

    if (renamed && !could_be_renamed(file, ahead ? ahead : count)) {
        printf("file %d still has the name that it had during an earlier write\n", file);
        bad++;
    }

    printf("file %d: %u writes acknowledged, up to %u found, %u units wrong\n", file, count, ahead ? ahead : count, bad);
    CloseHandle(h);

    return bad != 0;
}

int main(int argc, char** argv) {
    int failed = 0;

    if (argc < 4)
        return 2;

    dir = argv[2];
    seed = strtoull(argv[3], NULL, 10);

    if (!strcmp(argv[1], "prepare"))
        prepare();
    else if (!strcmp(argv[1], "run") && argc == 5) {
        HANDLE threads[FILES];

        InitializeCriticalSection(&ack_lock);
        ack_file = CreateFileA(argv[4], GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS, 0, NULL);

        for (int i = 0; i < FILES; i++) {
            threads[i] = CreateThread(NULL, 0, writer, (void*)(intptr_t)i, 0, NULL);
        }

        WaitForMultipleObjects(FILES, threads, TRUE, INFINITE);
    } else if (!strcmp(argv[1], "check") && argc == 4 + FILES) {
        for (int i = 0; i < FILES; i++) {
            failed |= check(i, (uint32_t)atoi(argv[4 + i]));
        }
    } else
        return 2;

    if (!failed)
        printf("ALL GOOD\n");

    return failed;
}
