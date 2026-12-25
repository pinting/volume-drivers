// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi
//
// WinBtrfsFork's checks of metadata: they mustn't read outside of a damaged block, and what they let pass must be safe
// to walk the way the driver does.
#include <stdlib.h>
#include <string.h>
#include "checkitem.h"

size_t LLVMFuzzerMutate(uint8_t* data, size_t size, size_t max);

enum { NODE = 0x4000 };
static const check_params params = {NODE, 0x1000, 4};
static volatile uint64_t sink;

// touch reads all of it, for the address sanitizer
static void touch(const uint8_t* p, size_t n) {
    while (n--)
        sink += *p++;
}

static void walk(const struct btrfs_key* key, const uint8_t* data, uint32_t size) {
    switch (key->type) {
        case BTRFS_XATTR_ITEM_KEY:
        case BTRFS_DIR_ITEM_KEY:
        case BTRFS_DIR_INDEX_KEY:
            while (size) {
                const struct btrfs_dir_item* di = (const struct btrfs_dir_item*)data;
                uint32_t len = sizeof(*di) + di->name_len + di->data_len;

                touch(data, len);

                data += len;
                size -= len;
            }

            break;
        case BTRFS_CHUNK_ITEM_KEY: {
            const struct btrfs_chunk* c = (const struct btrfs_chunk*)data;

            for (int i = 0; i < c->num_stripes; i++)
                touch((const uint8_t*)&c->stripe[i], sizeof(c->stripe[i]));

            if (c->type & BTRFS_BLOCK_GROUP_RAID5)
                sink += c->length / (c->num_stripes - 1);

            if (c->type & BTRFS_BLOCK_GROUP_RAID6)
                sink += c->length / (c->num_stripes - 2);

            if (c->type & BTRFS_BLOCK_GROUP_RAID10)
                sink += c->length / (c->num_stripes / c->sub_stripes);

            sink += c->length / c->stripe_len;

            break;
        }
        case BTRFS_EXTENT_DATA_KEY: {
            // what the driver does with a file's extents after this check: the inline data is copied, and buffers are
            // made
            const struct btrfs_file_extent_item* ed = (const struct btrfs_file_extent_item*)data;
            uint64_t end = 0;

            if (check_file_extent(&params, key->offset, data, size, &end))
                break;

            if (end < key->offset)
                __builtin_trap();

            if (ed->type == BTRFS_FILE_EXTENT_INLINE && ed->compression == BTRFS_COMPRESS_NONE)
                touch(data + offsetof(struct btrfs_file_extent_item, disk_bytenr), ed->ram_bytes);

            if (ed->type != BTRFS_FILE_EXTENT_INLINE && ed->disk_bytenr != 0 &&
                (ed->num_bytes > UINT32_MAX || ed->disk_num_bytes > UINT32_MAX ||
                 ed->num_bytes / params.sectorsize * 32 > UINT32_MAX))
                __builtin_trap();

            break;
        }
        default:
            touch(data, size);
    }
}

size_t LLVMFuzzerCustomMutator(uint8_t* data, size_t size, size_t max, unsigned seed) {
    struct btrfs_header* h = (struct btrfs_header*)data;

    // mostly an item's own data: a change anywhere in a block seldom gets past the keys and offsets
    if (size == NODE && seed % 4 && h->level == 0 && h->nritems && h->nritems < 400) {
        struct btrfs_item* it = (struct btrfs_item*)(data + sizeof(*h)) + (seed / 4) % h->nritems;

        if (it->size && it->size <= NODE - sizeof(*h) && it->offset <= NODE - sizeof(*h) - it->size) {
            it->size = (uint32_t)LLVMFuzzerMutate(data + sizeof(*h) + it->offset, it->size, it->size);

            return size;
        }
    }

    size = LLVMFuzzerMutate(data, size, max);

    return size;
}

int LLVMFuzzerTestOneInput(const uint8_t* data, size_t size) {
    uint32_t item;
    uint8_t* buf = calloc(1, NODE); // (of its exact size)

    memcpy(buf, data, size < NODE ? size : NODE);

    if (!check_tree_block(&params, buf, &item)) {
        const struct btrfs_header* h = (const struct btrfs_header*)buf;
        const struct btrfs_item* it = (const struct btrfs_item*)(buf + sizeof(*h));

        for (uint32_t i = 0; h->level == 0 && i < h->nritems; i++)
            walk(&it[i].key, buf + sizeof(*h) + it[i].offset, it[i].size);
    }

    free(buf);

    struct btrfs_super_block sb = {0};

    memcpy(&sb, data, size < sizeof(sb) ? size : sizeof(sb));
    check_superblock_values(&sb);

    return 0;
}
