// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// The benchmark command.

#include "blktest.h"

typedef struct {
    OVERLAPPED overlapped;
    uint8_t* data;
    bool busy;
} slot;

typedef struct {
    bool write;
    bool random;
    DWORD block;
    int depth; // queue depth
    uint64_t blocks;
    uint64_t sent;
    uint64_t done;
    rng_t numbers;
    slot* slots;
    HANDLE events[MAXIMUM_WAIT_OBJECTS];
} pass;

static void send_next(pass* p, int i) {
    slot* s = &p->slots[i];
    uint64_t offset = (p->random ? rng_next(&p->numbers) % p->blocks : p->sent) * p->block;
    BOOL ok;

    ResetEvent(p->events[i]);

    s->overlapped = (OVERLAPPED){
        .Offset = (DWORD)offset,
        .OffsetHigh = (DWORD)(offset >> 32),
        .hEvent = p->events[i],
    };

    if (p->write)
        ok = WriteFile(device.handle, s->data, p->block, NULL, &s->overlapped);
    else
        ok = ReadFile(device.handle, s->data, p->block, NULL, &s->overlapped);

    if (!ok && GetLastError() != ERROR_IO_PENDING)
        die(p->write ? "bench write" : "bench read");

    s->busy = true;
    p->sent++;
}

static void collect(pass* p, slot* s) {
    DWORD done;

    if (!GetOverlappedResult(device.handle, &s->overlapped, &done, FALSE) || done != p->block)
        die(p->write ? "bench write" : "bench read");

    s->busy = false;
    p->done++;
}

static void transfer(pass* p) {
    while (p->done < p->blocks) {
        for (int i = 0; i < p->depth; i++) {
            slot* s = &p->slots[i];

            if (s->busy && HasOverlappedIoCompleted(&s->overlapped))
                collect(p, s);

            if (!s->busy && p->sent < p->blocks)
                send_next(p, i);
        }

        if (p->done < p->blocks)
            WaitForMultipleObjects(p->depth, p->events, FALSE, 100);
    }
}

// Reads or writes all blocks. Returns the speed in MB/s.
static double run_pass(pass p) {
    LARGE_INTEGER frequency, start, end;

    rng_init(&p.numbers, 12345, p.write ? 1 : 2);

    for (int i = 0; i < p.depth; i++)
        p.events[i] = create_event(true);

    QueryPerformanceFrequency(&frequency);
    QueryPerformanceCounter(&start);
    transfer(&p);

    if (p.write && !FlushFileBuffers(device.handle))
        die("flush");

    QueryPerformanceCounter(&end);

    for (int i = 0; i < p.depth; i++)
        CloseHandle(p.events[i]);

    return (double)(p.blocks * p.block) / 1e6 * (double)frequency.QuadPart / (double)(end.QuadPart - start.QuadPart);
}

static slot* create_slots(DWORD block, int depth) {
    slot* slots = allocate_array(depth, sizeof(slot));
    uint64_t* data = allocate((size_t)block * depth);

    for (size_t i = 0; i < (size_t)block * depth / 8; i++)
        data[i] = i * 0x9E3779B97F4A7C15ULL;

    for (int i = 0; i < depth; i++)
        slots[i].data = (uint8_t*)data + (size_t)i * block;

    return slots;
}

int measure(const wchar_t* path, uint64_t mib, DWORD kib, int depth, bool random) {
    uint64_t total = mib << 20;
    DWORD block = kib << 10;
    double write, read;
    pass p;

    open_device(path);

    if (depth < 1 || depth > MAXIMUM_WAIT_OBJECTS || block == 0 || block % device.sector_size || total > device.size ||
        total < block) {
        printf("FATAL bad benchmark parameters\n");

        return 2;
    }

    p = (pass){
        .write = true,
        .random = random,
        .block = block,
        .depth = depth,
        .blocks = total / block,
        .slots = create_slots(block, depth),
    };

    write = run_pass(p);
    p.write = false;
    read = run_pass(p);

    printf("BENCH %s %lu KiB QD%d: write %.0f MB/s, read %.0f MB/s\n", random ? "random" : "sequential", kib, depth,
           write, read);

    return 0;
}
