// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Generates the contents of files, and reads and writes them.

#include "btrtest.h"

// Fills the buffer with 4 KiB blocks. These are either random or a random byte repeated, so that
// about half can be compressed.
void fill_blocks(uint8_t* p, uint32_t n, uint64_t seed, bool random) {
    for (uint32_t b = 0; b < n; b += SECTOR) {
        uint64_t x = (seed * 0x100000001b3ULL + b) | 1;

        if (random || ((b / SECTOR) + seed) % 2) {
            for (uint32_t i = 0; i < SECTOR; i += 8) {
                x ^= x << 13; x ^= x >> 7; x ^= x << 17;

                memcpy(p + b + i, &x, 8);
            }
        } else
            memset(p + b, (int)(x & 0xff), SECTOR);
    }
}

uint64_t draw(uint64_t* s) {
    *s ^= *s >> 12;
    *s ^= *s << 25;
    *s ^= *s >> 27;

    return *s * 0x2545F4914F6CDD1DULL;
}

uint32_t draw_below(uint64_t* s, uint32_t n) {
    return n ? (uint32_t)(draw(s) % n) : 0;
}

void draw_bytes(uint64_t* s, uint8_t* p, uint32_t n) {
    for (uint32_t i = 0; i < n; i += 8) {
        uint64_t v = draw(s);

        memcpy(p + i, &v, n - i < 8 ? n - i : 8);
    }
}

bool write_at(HANDLE h, uint64_t offset, const uint8_t* p, uint32_t n) {
    OVERLAPPED o = { .Offset = (DWORD)offset, .OffsetHigh = (DWORD)(offset >> 32) };
    DWORD done;

    return WriteFile(h, p, n, &done, &o) && done == n;
}

// At the end of the file this succeeds and reads 0 bytes.
bool read_at(HANDLE h, uint64_t offset, uint8_t* p, uint32_t n, DWORD* got) {
    OVERLAPPED o = { .Offset = (DWORD)offset, .OffsetHigh = (DWORD)(offset >> 32) };

    *got = 0;

    return ReadFile(h, p, n, got, &o) || GetLastError() == ERROR_HANDLE_EOF;
}
