// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// A libFuzzer target for the checks that WinBtrfsFork does on metadata. These must never read
// beyond the end of a damaged block. If a block passes, it has to be safe to use it in the same way
// as the driver does.

#include <stdlib.h>
#include <string.h>

#include "checkitem.h"

#define NODE_SIZE 0x4000
#define DATA_SIZE (NODE_SIZE - sizeof(struct btrfs_header)) // the offsets of items are relative to this

static const check_params params = { NODE_SIZE, 0x1000, 4 };
static volatile uint64_t sink;

size_t LLVMFuzzerMutate(uint8_t* data, size_t size, size_t max);

// Reads all of the data, so that the address sanitizer can check it.
static void touch(const void* data, size_t size) {
    const uint8_t* bytes = data;

    for (size_t i = 0; i < size; i++)
        sink += bytes[i];
}

static void walk_names(const uint8_t* data, uint32_t size) {
    while (size) {
        const struct btrfs_dir_item* item = (const struct btrfs_dir_item*)data;
        uint32_t length = sizeof(*item) + item->name_len + item->data_len;

        touch(data, length);

        data += length;
        size -= length;
    }
}

static void use_chunk(const struct btrfs_chunk* chunk) {
    touch(chunk->stripe, chunk->num_stripes * sizeof(chunk->stripe[0]));

    if (chunk->type & BTRFS_BLOCK_GROUP_RAID5)
        sink += chunk->length / (chunk->num_stripes - 1);

    if (chunk->type & BTRFS_BLOCK_GROUP_RAID6)
        sink += chunk->length / (chunk->num_stripes - 2);

    if (chunk->type & BTRFS_BLOCK_GROUP_RAID10)
        sink += chunk->length / (chunk->num_stripes / chunk->sub_stripes);

    sink += chunk->length / chunk->stripe_len;
}

// Does the same as the driver with a file's extents after the check, i.e. copies inline data and
// allocates buffers.
static void use_extent(uint64_t offset, const uint8_t* data, uint32_t size) {
    const struct btrfs_file_extent_item* extent = (const struct btrfs_file_extent_item*)data;
    uint64_t end = 0;

    if (check_file_extent(&params, offset, data, size, &end))
        return;

    if (end < offset)
        __builtin_trap();

    if (extent->type == BTRFS_FILE_EXTENT_INLINE) {
        if (extent->compression == BTRFS_COMPRESS_NONE)
            touch(data + offsetof(struct btrfs_file_extent_item, disk_bytenr), extent->ram_bytes);

        return;
    }

    if (extent->disk_bytenr && (extent->num_bytes > UINT32_MAX || extent->disk_num_bytes > UINT32_MAX ||
                                extent->num_bytes / params.sectorsize * 32 > UINT32_MAX))
        __builtin_trap();
}

static void use_item(const struct btrfs_key* key, const uint8_t* data, uint32_t size) {
    switch (key->type) {
        case BTRFS_XATTR_ITEM_KEY:
        case BTRFS_DIR_ITEM_KEY:
        case BTRFS_DIR_INDEX_KEY:
            walk_names(data, size);
            break;
        case BTRFS_CHUNK_ITEM_KEY:
            use_chunk((const struct btrfs_chunk*)data);
            break;
        case BTRFS_EXTENT_DATA_KEY:
            use_extent(key->offset, data, size);
            break;
        default:
            touch(data, size);
    }
}

// Mostly changes the data of an item, as changing a random part of a block hardly ever gets past
// the checks for keys and offsets.
size_t LLVMFuzzerCustomMutator(uint8_t* data, size_t size, size_t max, unsigned seed) {
    struct btrfs_header* header = (struct btrfs_header*)data;
    struct btrfs_item* item;

    if (size != NODE_SIZE || seed % 4 == 0 || header->level || !header->nritems || header->nritems >= 400)
        return LLVMFuzzerMutate(data, size, max);

    item = (struct btrfs_item*)(header + 1) + seed / 4 % header->nritems;

    if (!item->size || item->size > DATA_SIZE || item->offset > DATA_SIZE - item->size)
        return LLVMFuzzerMutate(data, size, max);

    item->size = (uint32_t)LLVMFuzzerMutate(data + sizeof(*header) + item->offset, item->size, item->size);

    return size;
}

static void check_block(const uint8_t* data, size_t size) {
    uint8_t* block = calloc(1, NODE_SIZE); // allocate the exact size for the address sanitizer
    const struct btrfs_header* header = (const struct btrfs_header*)block;
    const struct btrfs_item* items = (const struct btrfs_item*)(header + 1);
    uint32_t wrong_item;

    memcpy(block, data, size < NODE_SIZE ? size : NODE_SIZE);

    if (!check_tree_block(&params, block, &wrong_item) && header->level == 0)
        for (uint32_t i = 0; i < header->nritems; i++)
            use_item(&items[i].key, block + sizeof(*header) + items[i].offset, items[i].size);

    free(block);
}

int LLVMFuzzerTestOneInput(const uint8_t* data, size_t size) {
    struct btrfs_super_block super = { 0 };

    check_block(data, size);
    memcpy(&super, data, size < sizeof(super) ? size : sizeof(super));
    check_superblock_values(&super);

    return 0;
}
