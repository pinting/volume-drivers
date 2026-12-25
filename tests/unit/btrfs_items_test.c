// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi
//
// WinBtrfsFork's checks of metadata (btrfs/src/checkitem.c) on real file systems: nothing that Linux' tools or the
// driver wrote may be refused, nor what was there before (blocks of older generations are looked at, too).
//
// usage: btrfs_items_test [--seeds DIR] IMAGE...     --seeds writes some blocks into DIR, for fuzz_btrfs
#define _GNU_SOURCE
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include "checkitem.h"

static uint32_t crc32c(const uint8_t* p, size_t n) {
    uint32_t c = ~0u;

    while (n--) {
        c ^= *p++;

        for (int i = 0; i < 8; i++)
            c = (c >> 1) ^ (0x82f63b78 & -(c & 1));
    }

    return ~c;
}

static int scan(const char* path, const char* seeds) {
    static struct btrfs_super_block sb;
    static uint8_t block[0x10000];
    int fd = open(path, O_RDONLY);

    if (fd < 0 || pread(fd, &sb, sizeof(sb), 0x10000) != sizeof(sb) || sb.magic != BTRFS_MAGIC) {
        fprintf(stderr, "%s: no Btrfs\n", path);

        return 1;
    }

    const char* wrong = check_superblock_values(&sb);

    if (wrong) {
        fprintf(stderr, "%s: the superblock's %s is refused\n", path, wrong);

        return 1;
    }

    static const uint32_t sizes[] = {4, 8, 32, 32};
    check_params p = {sb.nodesize, sb.sectorsize, sizes[sb.csum_type & 3]};

    // the bootstrap chunks
    for (uint32_t pos = 0; pos + sizeof(struct btrfs_key) < sb.sys_chunk_array_size;) {
        struct btrfs_key* k = (struct btrfs_key*)&sb.sys_chunk_array[pos];
        pos += sizeof(*k);
        struct btrfs_chunk* c = (struct btrfs_chunk*)&sb.sys_chunk_array[pos];

        if ((wrong = check_chunk(c, sb.sys_chunk_array_size - pos, k->offset, sb.sectorsize))) {
            fprintf(stderr, "%s: a system chunk's %s is refused\n", path, wrong);

            return 1;
        }

        pos += offsetof(struct btrfs_chunk, stripe) + c->num_stripes * sizeof(struct btrfs_stripe);
    }

    int blocks = 0, items = 0, bad = 0, types[256] = {0};
    const off_t size = lseek(fd, 0, SEEK_END);

    for (off_t off = 0; off < size;) {
        // (over the holes of sparse images)
        off_t data = lseek(fd, off, SEEK_DATA);

        if (data < 0)
            break;

        if (data > off)
            off = data - data % sb.sectorsize;

        struct btrfs_header* h = (struct btrfs_header*)block;
        off_t here = off;
        off += sb.sectorsize;

        if (pread(fd, block, sb.nodesize, here) != (ssize_t)sb.nodesize)
            continue;

        const uint8_t* fsid = sb.incompat_flags & BTRFS_FEATURE_INCOMPAT_METADATA_UUID ? sb.metadata_uuid : sb.fsid;

        if (memcmp(h->fsid, fsid, BTRFS_UUID_SIZE) || here == 0x10000 || h->bytenr % sb.sectorsize)
            continue;

        if (sb.csum_type == BTRFS_CSUM_TYPE_CRC32 && crc32c(block + 32, sb.nodesize - 32) != *(uint32_t*)h->csum)
            continue;

        blocks++;
        items += h->nritems;
        uint32_t item;

        if ((wrong = check_tree_block(&p, block, &item))) {
            const struct btrfs_item* it = (const struct btrfs_item*)(block + sizeof(*h)) + item;

            fprintf(stderr, "%s: at %llx (tree %llu, level %u, generation %llu) item %u (%llx,%x,%llx), size %u: %s is refused\n", path,
                (long long)here, (long long)h->owner, h->level, (long long)h->generation, item, (long long)it->key.objectid, it->key.type,
                (long long)it->key.offset, it->size, wrong);

            bad++;
        } else if (h->level == 0) {
            int news = 0;
            uint64_t file = 0, end = 0;

            for (uint32_t i = 0; i < h->nritems; i++) {
                const struct btrfs_item* it = (const struct btrfs_item*)(block + sizeof(*h)) + i;
                news |= !types[it->key.type]++;

                if (it->key.type != BTRFS_EXTENT_DATA_KEY)
                    continue;

                if (it->key.objectid != file)
                    end = 0;

                file = it->key.objectid;

                if ((wrong = check_file_extent(&p, it->key.offset, block + sizeof(*h) + it->offset, it->size, &end))) {
                    fprintf(stderr, "%s: at %llx: the extent of file %llu at %llx: %s is refused\n", path, (long long)here, (long long)file,
                        (long long)it->key.offset, wrong);

                    bad++;
                }
            }

            if (seeds && news && sb.nodesize == 0x4000) {
                char name[4096];

                snprintf(name, sizeof(name), "%s/%08x", seeds, *(uint32_t*)h->csum);

                FILE* f = fopen(name, "wb");

                if (f) {
                    fwrite(block, 1, sb.nodesize, f);
                    fclose(f);
                }
            }
        }
    }

    close(fd);
    printf("%s: %d tree blocks, %d items, of types", path, blocks, items);

    for (int i = 0; i < 256; i++)
        if (types[i])
            printf(" %x", i);

    printf("; %d refused\n", bad);

    return bad || !blocks;
}

int main(int argc, char** argv) {
    const char* seeds = NULL;
    int rc = 0, i = 1;

    if (argc > 2 && !strcmp(argv[1], "--seeds")) {
        seeds = argv[2];
        i = 3;
    }

    for (; i < argc; i++)
        rc |= scan(argv[i], seeds);

    return rc;
}
