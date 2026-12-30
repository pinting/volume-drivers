// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Random numbers, and buffers that can be invalid.

#include "anyreq.h"

uint64_t next_random(worker* w) {
    w->random ^= w->random << 13;
    w->random ^= w->random >> 7;
    w->random ^= w->random << 17;

    return w->random * 0x2545f4914f6cdd1dull;
}

uint32_t below(worker* w, uint32_t n) {
    return (uint32_t)((next_random(w) >> 32) % n);
}

uint64_t choose_number(worker* w) {
    static const uint64_t special[] = {
        0, 1, 2, 8, 0x1000, 0xffff, 0x10000, 0x7fffffff, 0x80000000, 0xffffffff, 0x100000000, 0x10000000000,
        0x7ffffffffffff000, INT64_MAX, 0x8000000000000000, UINT64_MAX - 0xfff, UINT64_MAX - 1, UINT64_MAX,
    };

    switch (below(w, 4)) {
        case 0:
            return special[below(w, ARRAYSIZE(special))];
        case 1:
            return below(w, 64);
        case 2:
            return (uint64_t)below(w, 256) * 0x1000;
        default:
            return next_random(w) >> below(w, 64);
    }
}

ULONG choose_size(worker* w) {
    switch (below(w, 6)) {
        case 0:
            return below(w, 8);
        case 1:
            return below(w, 2) ? ROOM : 0xffffffff - below(w, 16);
        case 2:
            return below(w, ROOM);
        default:
            return below(w, 300);
    }
}

static void fill(worker* w, uint8_t* p, ULONG size) {
    ULONG some = min(size, 4096);

    switch (below(w, 4)) {
        case 0:
            memset(p, below(w, 2) ? 0 : 0xff, size);

            break;
        case 1:
            for (ULONG i = 0; i + 8 <= some; i += 8)
                *(uint64_t UNALIGNED*)(p + i) = choose_number(w);

            break;
        case 2:
            for (ULONG i = 0; i + 4 <= some; i += 4)
                *(uint32_t UNALIGNED*)(p + i) = (uint32_t)choose_number(w);

            break;
        default:
            for (ULONG i = 0; i < some; i++)
                p[i] = (uint8_t)next_random(w);
    }

    if (size >= 8 && !below(w, 3))
        *(uint64_t UNALIGNED*)p = (uintptr_t)w->other;
}

uint8_t* choose_buffer(worker* w, ULONG size) {
    ULONG used = min(size, ROOM);
    uint8_t* p;

    switch (below(w, 14)) {
        case 0:
            return NULL;
        case 1:
            return w->constant + ROOM - used;
        case 2:
        case 3:
            return w->going + ROOM - used;
        case 4:
            return (uint8_t*)(0xfffff78000000000ull + below(w, 0x1000)); // this is mapped, but belongs to the kernel
        case 5:
            return (uint8_t*)(0xffff800000000000ull + (next_random(w) >> 20));
        case 6:
            return w->good + ROOM - below(w, used + 1); // too short
        case 7:
        case 8:
            return w->changing;
        default:
            break;
    }

    p = w->good + ROOM - used; // ends just before the unmapped page

    if (below(w, 4))
        p = (uint8_t*)((uintptr_t)p & ~(uintptr_t)15);

    fill(w, p, used);

    return p;
}

void init_worker(worker* w, int number, uint64_t seed) {
    wchar_t path[MAX_PATH];
    DWORD done;

    w->random = (seed + 1) * 0x9e3779b97f4a7c15ull + (uint64_t)number * 0xbf58476d1ce4e5b9ull + 1;
    w->good = VirtualAlloc(NULL, ROOM + 0x10000, MEM_RESERVE, PAGE_NOACCESS);
    w->good = VirtualAlloc(w->good, ROOM, MEM_COMMIT, PAGE_READWRITE);
    w->constant = VirtualAlloc(NULL, ROOM, MEM_RESERVE | MEM_COMMIT, PAGE_READWRITE);
    w->going = VirtualAlloc(NULL, ROOM, MEM_RESERVE | MEM_COMMIT, PAGE_READWRITE);
    w->changing = VirtualAlloc(NULL, ROOM, MEM_RESERVE | MEM_COMMIT, PAGE_READWRITE);
    w->event = CreateEventW(NULL, TRUE, FALSE, NULL);
    w->since = (LONG64)GetTickCount64();

    swprintf(path, MAX_PATH, L"%ls\\other%d", dir, number);

    w->other = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, OPEN_ALWAYS, 0, NULL);

    if (!w->good || !w->constant || !w->going || !w->changing || !w->event || w->other == INVALID_HANDLE_VALUE) {
        printf("couldn't start: error %lu\n", GetLastError());
        exit(1);
    }

    for (int i = 0; i < ROOM; i++)
        w->constant[i] = w->going[i] = (uint8_t)next_random(w);

    WriteFile(w->other, w->constant, ROOM, &done, NULL);
    VirtualProtect(w->constant, ROOM, PAGE_READONLY, &done);
}
