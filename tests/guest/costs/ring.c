// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "costs.h"
#include "../ring.h"

#define BLOCK 4096u

void overwrite_ring(const char* path, uint32_t blocks, int count, bool through, bool flush) {
    HANDLE h = open_file(path, GENERIC_WRITE, OPEN_EXISTING, through ? FILE_FLAG_NO_BUFFERING : 0);
    char* buf = VirtualAlloc(NULL, BLOCK, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    io_ring ring;

    if (!open_ring(&ring))
        fail("creating the ring");

    memcpy(buf, data, BLOCK);

    for (int i = 0; i < count; i++) {
        buf[0] = (char)i;

        if (!ring_write(&ring, h, buf, BLOCK, (uint64_t)(next_random() % blocks) * BLOCK, through))
            fail("writing");

        if (flush && !ring_flush(&ring, h))
            fail("flushing");
    }

    ring.close(ring.ring);
    VirtualFree(buf, 0, MEM_RELEASE);
    CloseHandle(h);
}
