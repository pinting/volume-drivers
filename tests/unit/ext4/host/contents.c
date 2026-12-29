// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Calculates checksums for the contents of files.

#include <stdlib.h>
#include <string.h>

#include "e4_crc.h"
#include "e4walk.h"

#define BUFFER_SIZE (1 << 21)
#define BIG_HOLE (1 << 20)

typedef uint32_t matrix[32]; // over GF(2)

static uint32_t apply(const matrix m, uint32_t vector) {
    uint32_t sum = 0;

    for (int i = 0; vector; vector >>= 1, i++)
        if (vector & 1)
            sum ^= m[i];

    return sum;
}

static void square(matrix out, const matrix m) {
    for (int i = 0; i < 32; i++)
        out[i] = apply(m, m[i]);
}

// Extends a crc32c by this number of zero bytes. As in zlib's crc32_combine, this starts with the
// operator for one zero byte and squares it as often as needed.
static uint32_t add_zeros(uint32_t crc, uint64_t count) {
    matrix operators[2];
    int now = 0;

    // operators for one, two and four zero bits
    operators[0][0] = 0x82F63B78u;

    for (int i = 1; i < 32; i++)
        operators[0][i] = 1u << (i - 1);

    for (int i = 0; i < 2; i++, now ^= 1)
        square(operators[now ^ 1], operators[now]);

    for (; count; count >>= 1) {
        square(operators[now ^ 1], operators[now]);
        now ^= 1;

        if (count & 1)
            crc = apply(operators[now], crc);
    }

    return crc;
}

// Returns the size of the hole at this offset if it's large enough to be worth skipping.
static uint64_t find_big_hole(struct e4_inode* inode, uint64_t offset, uint32_t block_size) {
    struct e4_map map;
    uint64_t size;

    if (offset % block_size || e4_read_needs_core(inode))
        return 0;

    if (e4_bmap(inode, (uint32_t)(offset / block_size), UINT32_MAX, &map) || map.kind != E4_MAP_HOLE)
        return 0;

    size = (uint64_t)map.len * block_size;

    return size >= BIG_HOLE ? size : 0;
}

void describe_contents(struct e4_inode* inode, uint64_t size, char* out) {
    static const size_t chunks[] = { 4093, 65536, 1 << 20, 512, 1000003 };
    char* buffer = malloc(BUFFER_SIZE);
    struct e4_statfs volume;
    uint32_t crc = ~0u;
    size_t done;

    e4_statfs(fs, &volume);
    e4_ilock_shared(inode);

    for (uint64_t offset = 0, reads = 0; offset < size; offset += done) {
        uint64_t hole = find_big_hole(inode, offset, volume.block_size);
        char* data;
        int err;

        if (hole) {
            done = hole < size - offset ? hole : size - offset;
            crc = add_zeros(crc, done);

            continue;
        }

        data = buffer + (reads + 1) % 2; // use odd addresses as well
        err = e4_read(inode, offset, data, chunks[reads++ % COUNT(chunks)], &done);

        if (err || !done) {
            fail("read of inode %u at %llu: %s", e4_ino(inode), (unsigned long long)offset,
                 err ? e4_strerror(err) : "nothing came");

            break;
        }

        crc = e4_crc32c(crc, data, done);
    }

    e4_iunlock(inode);
    free(buffer);
    sprintf(out, "%08x", ~crc);
}
