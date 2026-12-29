// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Unbuffered overlapped I/O on the large file.

#include "fsbench.h"

#define PAGE 4096

typedef struct {
    OVERLAPPED overlapped; // has to be first, as this is what the completion port returns
    uint8_t* data;
} slot;

typedef struct {
    const direct_load* load;
    HANDLE file;
    uint64_t random; // state of the random number generator
    uint64_t sent;
} sender;

static HANDLE open_direct(const wchar_t* path, DWORD access, DWORD disposition) {
    HANDLE h = CreateFileW(path, access, 0, NULL, disposition, FILE_FLAG_NO_BUFFERING | FILE_FLAG_OVERLAPPED, NULL);

    if (h == INVALID_HANDLE_VALUE)
        fail("CreateFile (unbuffered)");

    return h;
}

void create_large(const wchar_t* path) {
    HANDLE h = open_direct(path, GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS);
    LARGE_INTEGER size = { .QuadPart = (LONGLONG)LARGE_SIZE };

    if (!SetFilePointerEx(h, size, NULL, FILE_BEGIN) || !SetEndOfFile(h))
        fail("SetEndOfFile");

    CloseHandle(h);
}

// Starts every page that gets written with its offset in the file. This allows check_stamps to
// verify that all of the data ended up in the right place, whichever slot it was sent from.
static void put_stamps(uint8_t* data, uint64_t offset, DWORD size) {
    for (DWORD i = 0; i < size; i += PAGE)
        *(uint64_t*)(data + i) = offset + i;
}

static void send_next(sender* s, slot* slot) {
    const direct_load* load = s->load;
    uint64_t block = load->random ? next_random(&s->random) % (LARGE_SIZE / load->block) : s->sent;
    uint64_t offset = block * load->block;
    BOOL ok;

    memset(&slot->overlapped, 0, sizeof(slot->overlapped));

    slot->overlapped.Offset = (DWORD)offset;
    slot->overlapped.OffsetHigh = (DWORD)(offset >> 32);

    if (load->write) {
        put_stamps(slot->data, offset, load->block);

        ok = WriteFile(s->file, slot->data, load->block, NULL, &slot->overlapped);
    } else
        ok = ReadFile(s->file, slot->data, load->block, NULL, &slot->overlapped);

    if (!ok && GetLastError() != ERROR_IO_PENDING)
        fail(load->write ? "WriteFile" : "ReadFile");

    s->sent++;
}

static slot* create_slots(const direct_load* load, uint64_t seed) {
    slot* slots = calloc((size_t)load->depth, sizeof(slot));

    for (int i = 0; i < load->depth; i++) {
        slots[i].data = VirtualAlloc(NULL, load->block, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

        if (!slots[i].data)
            fail("VirtualAlloc");

        fill_pattern(slots[i].data, load->block, seed + (uint64_t)i);
    }

    return slots;
}

static void free_slots(slot* slots, int count) {
    for (int i = 0; i < count; i++)
        VirtualFree(slots[i].data, 0, MEM_RELEASE);

    free(slots);
}

static slot* wait_for_one(HANDLE port, DWORD size) {
    OVERLAPPED* overlapped = NULL;
    ULONG_PTR key;
    DWORD done;

    if (!GetQueuedCompletionStatus(port, &done, &key, &overlapped, INFINITE))
        fail("GetQueuedCompletionStatus");

    if (done != size) {
        fprintf(stderr, "FSBENCH_ERROR: short transfer %lu\n", done);
        exit(1);
    }

    return (slot*)overlapped;
}

// Returns the time taken by the requests in seconds.
double run_direct(const wchar_t* path, const direct_load* load, uint64_t seed) {
    DWORD access = load->write ? GENERIC_READ | GENERIC_WRITE : GENERIC_READ;
    sender s = { .load = load, .file = open_direct(path, access, OPEN_EXISTING), .random = seed };
    HANDLE port = CreateIoCompletionPort(s.file, NULL, 0, 1);
    slot* slots = create_slots(load, seed);
    double start, seconds;

    if (!port)
        fail("CreateIoCompletionPort");

    start = get_seconds();

    for (int i = 0; i < load->depth && s.sent < load->requests; i++)
        send_next(&s, &slots[i]);

    for (uint64_t done = 0; done < load->requests; done++) {
        slot* free_slot = wait_for_one(port, load->block);

        if (s.sent < load->requests)
            send_next(&s, free_slot);
    }

    if (load->write && !FlushFileBuffers(s.file))
        fail("FlushFileBuffers");

    seconds = get_seconds() - start;

    free_slots(slots, load->depth);
    CloseHandle(port);
    CloseHandle(s.file);

    return seconds;
}

// Reads the large file through the cache, and checks that every page starts with its offset.
void check_stamps(const wchar_t* path) {
    HANDLE h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, FILE_FLAG_SEQUENTIAL_SCAN, NULL);
    uint8_t* data = malloc(LARGE_BLOCK);

    if (h == INVALID_HANDLE_VALUE || !data)
        fail("CreateFile (check)");

    for (uint64_t offset = 0; offset < LARGE_SIZE; offset += LARGE_BLOCK) {
        DWORD done;

        if (!ReadFile(h, data, LARGE_BLOCK, &done, NULL) || done != LARGE_BLOCK)
            fail("ReadFile (check)");

        for (DWORD i = 0; i < LARGE_BLOCK; i += PAGE) {
            uint64_t stamp = *(uint64_t*)(data + i);

            if (stamp == offset + i)
                continue;

            fprintf(stderr, "FSBENCH_ERROR: the page at %llu holds %llu's data\n", offset + i, stamp);
            exit(1);
        }
    }

    free(data);
    CloseHandle(h);
}
