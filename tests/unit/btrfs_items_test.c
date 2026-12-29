// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests WinBtrfsFork's checks of metadata (btrfs/src/checkitem.c) on real filesystems. Nothing
// written by Linux's tools or by the driver should be refused, including blocks left over from
// older generations.
// usage: btrfs_items_test [--seeds DIR] IMAGE...
//     --seeds writes some of the blocks to DIR, for fuzz_btrfs

#define _GNU_SOURCE
#include <fcntl.h>
#include <stdlib.h>
#include <unistd.h>

#include "check.h"
#include "checkitem.h"

#define SUPERBLOCK 0x10000
#define NODE_MAX 0x10000
#define CHECKSUM_SIZE 32 // size of the checksum at the start of a block
#define SEED_NODE 0x4000 // flag used by fuzz_btrfs

typedef struct {
    const char* path;
    int fd;
    struct btrfs_super_block super;
    check_params params;
    int blocks;
    int items;
    int types[256];
} image;

typedef struct {
    off_t offset;
    union {
        struct btrfs_header header;
        uint8_t bytes[NODE_MAX];
    };
} tree_block;

static uint32_t get_crc32c(const uint8_t* data, size_t size) {
    uint32_t crc = ~0u;

    for (size_t i = 0; i < size; i++) {
        crc ^= data[i];

        for (int bit = 0; bit < 8; bit++)
            crc = crc >> 1 ^ (0x82f63b78 & -(crc & 1));
    }

    return ~crc;
}

static const struct btrfs_item* get_item(const tree_block* b, uint32_t number) {
    return (const struct btrfs_item*)(&b->header + 1) + number;
}

static const uint8_t* get_data(const tree_block* b, const struct btrfs_item* item) {
    return (const uint8_t*)(&b->header + 1) + item->offset;
}

static void check_system_chunks(const image* i) {
    uint32_t size = i->super.sys_chunk_array_size;
    uint32_t position = 0;

    while (position + sizeof(struct btrfs_key) < size) {
        const struct btrfs_key* key = (const struct btrfs_key*)&i->super.sys_chunk_array[position];
        const struct btrfs_chunk* chunk = (const struct btrfs_chunk*)(key + 1);
        const char* wrong;

        position += sizeof(*key);
        wrong = check_chunk(chunk, size - position, key->offset, i->super.sectorsize);

        CHECK(!wrong, "%s: a system chunk's %s is refused", i->path, wrong);

        if (wrong)
            return;

        position += offsetof(struct btrfs_chunk, stripe) + chunk->num_stripes * sizeof(struct btrfs_stripe);
    }
}

// Returns whether what we've read is a tree block of this filesystem.
static bool is_tree_block(const image* i, const tree_block* b) {
    const struct btrfs_super_block* s = &i->super;
    const uint8_t* id = s->incompat_flags & BTRFS_FEATURE_INCOMPAT_METADATA_UUID ? s->metadata_uuid : s->fsid;

    if (memcmp(b->header.fsid, id, BTRFS_UUID_SIZE) || b->offset == SUPERBLOCK || b->header.bytenr % s->sectorsize)
        return false;

    if (s->csum_type != BTRFS_CSUM_TYPE_CRC32)
        return true;

    return get_crc32c(b->bytes + CHECKSUM_SIZE, s->nodesize - CHECKSUM_SIZE) == *(const uint32_t*)b->header.csum;
}

static void check_extents(const image* i, const tree_block* b) {
    uint64_t file = 0, end = 0;

    for (uint32_t n = 0; n < b->header.nritems; n++) {
        const struct btrfs_item* item = get_item(b, n);
        const char* wrong;

        if (item->key.type != BTRFS_EXTENT_DATA_KEY)
            continue;

        if (item->key.objectid != file)
            end = 0;

        file = item->key.objectid;
        wrong = check_file_extent(&i->params, item->key.offset, get_data(b, item), item->size, &end);

        CHECK(!wrong, "%s: at %llx: the extent of file %llu at %llx: %s is refused", i->path, (long long)b->offset,
              (long long)file, (long long)item->key.offset, wrong);
    }
}

// Counts the types of items. Returns whether there was one that we hadn't seen before.
static bool count_types(image* i, const tree_block* b) {
    bool new = false;

    for (uint32_t n = 0; n < b->header.nritems; n++)
        if (!i->types[get_item(b, n)->key.type]++)
            new = true;

    return new;
}

static void write_seed(const tree_block* b, uint32_t size, const char* folder) {
    char path[4096];
    FILE* file;

    snprintf(path, sizeof(path), "%s/%08x", folder, *(const uint32_t*)b->header.csum);

    file = fopen(path, "wb");

    if (!file || fwrite(b->bytes, 1, size, file) != size) {
        perror(path);
        exit(2);
    }

    fclose(file);
}

static void check_block(image* i, const tree_block* b, const char* seeds) {
    uint32_t number;
    const char* wrong = check_tree_block(&i->params, b->bytes, &number);

    i->blocks++;
    i->items += b->header.nritems;

    CHECK(!wrong, "%s: at %llx (tree %llu, level %u, generation %llu) item %u: %s is refused", i->path,
          (long long)b->offset, (long long)b->header.owner, b->header.level, (long long)b->header.generation, number,
          wrong);

    if (wrong || b->header.level)
        return;

    check_extents(i, b);

    if (count_types(i, b) && seeds && i->super.nodesize == SEED_NODE)
        write_seed(b, i->super.nodesize, seeds);
}

static void check_blocks(image* i, const char* seeds) {
    static tree_block b;
    const uint32_t step = i->super.sectorsize, size = i->super.nodesize;

    // skip the holes in sparse images
    for (off_t data = lseek(i->fd, 0, SEEK_DATA); data >= 0; data = lseek(i->fd, b.offset + step, SEEK_DATA)) {
        b.offset = data - data % step;

        if (pread(i->fd, b.bytes, size, b.offset) == (ssize_t)size && is_tree_block(i, &b))
            check_block(i, &b, seeds);
    }
}

static bool open_image(image* i) {
    static const uint32_t checksum_sizes[] = { 4, 8, 32, 32 };
    struct btrfs_super_block* s = &i->super;

    i->fd = open(i->path, O_RDONLY);

    if (i->fd < 0 || pread(i->fd, s, sizeof(*s), SUPERBLOCK) != sizeof(*s) || s->magic != BTRFS_MAGIC ||
        s->nodesize > NODE_MAX)
        return false;

    i->params = (check_params){ s->nodesize, s->sectorsize, checksum_sizes[s->csum_type & 3] };

    return true;
}

static void check_file_system(const char* path, const char* seeds) {
    static image i;
    const char* wrong;

    i = (image){ .path = path };

    if (!open_image(&i)) {
        fprintf(stderr, "%s: no Btrfs\n", path);
        exit(2);
    }

    wrong = check_superblock_values(&i.super);

    CHECK(!wrong, "%s: the superblock's %s is refused", path, wrong);
    check_system_chunks(&i);
    check_blocks(&i, seeds);
    CHECK(i.blocks, "%s: no tree blocks", path);
    close(i.fd);

    printf("%s: %d tree blocks, %d items, of types", path, i.blocks, i.items);

    for (int type = 0; type < 256; type++)
        if (i.types[type])
            printf(" %x", type);

    printf("\n");
}

int main(int argc, char** argv) {
    const char* seeds = NULL;
    int first = 1;

    if (argc > 2 && !strcmp(argv[1], "--seeds")) {
        seeds = argv[2];
        first = 3;
    }

    for (int i = first; i < argc; i++)
        check_file_system(argv[i], seeds);

    return finish("checks of metadata");
}
