// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// A libFuzzer target for WinExt4's core. The input is the start of a 16 MiB device, and the rest of
// it is zeroes. This gets mounted read-only, with the journal being replayed in memory. We then
// read every directory, look up every name, and read files, symbolic links and extended attributes,
// with a limit on the amount of work. If the length of the input is even we correct the
// superblock's checksum, so that mutations get past it. If it's odd we don't, which tests the
// checksum itself.

#include <stdlib.h>
#include <string.h>

#include "e4.h"
#include "e4_crc.h"
#include "ondisk.h"
#include "os_host.h"

#define DEVICE_SIZE (16ull << 20)
#define SECTOR 512
#define DEEPEST 8
#define ENTRIES_MAX 64
#define BUDGET 2000

typedef struct {
    char name[256];
    unsigned length;
    uint32_t ino;
} entry;

typedef struct {
    entry entries[ENTRIES_MAX];
    int count;
} listing;

static struct e4_fs* fs;
static int budget;

static int read_attribute(void* context, int index, const char* name, unsigned length, uint32_t size) {
    char value[256];
    size_t done;

    e4_xattr_get(context, index, name, length, value, sizeof(value), &done);

    return --budget <= 0;
}

static int add_entry(void* context, const char* name, unsigned length, uint32_t ino, unsigned type, uint64_t next) {
    listing* l = context;
    entry* e = &l->entries[l->count];

    if (l->count == ENTRIES_MAX || --budget <= 0)
        return 1;

    memcpy(e->name, name, length);

    e->length = length;
    e->ino = ino;
    l->count++;

    return 0;
}

static void read_file(struct e4_inode* inode, uint64_t size) {
    char data[8192];
    size_t done;

    e4_read(inode, 0, data, sizeof(data), &done);

    if (size > sizeof(data))
        e4_read(inode, size - 100, data, 100, &done);
}

static void read_link(struct e4_inode* inode) {
    char target[8192];
    size_t done;

    e4_readlink(inode, target, sizeof(target), &done);
}

static listing* read_folder(struct e4_inode* folder, uint64_t size) {
    listing* l = calloc(1, sizeof(*l));

    // large files can take a long time, and might even contain themselves
    budget -= (int)(size >> 21 < 1000 ? size >> 21 : 1000);

    e4_readdir(folder, 0, add_entry, l);

    for (int i = 0; i < l->count; i++) {
        uint32_t ino;
        unsigned type;

        e4_lookup(folder, l->entries[i].name, l->entries[i].length, &ino, &type);
    }

    return l;
}

static void walk(uint32_t ino, int depth) {
    struct e4_inode* inode;
    struct e4_attr attributes;
    listing* l = NULL;

    if (depth > DEEPEST || budget <= 0 || e4_iget(fs, ino, &inode))
        return;

    e4_getattr(inode, &attributes);
    e4_ilock_shared(inode);
    e4_xattr_list(inode, read_attribute, inode);

    switch (attributes.mode & E4_S_IFMT) {
        case E4_S_IFREG:
            read_file(inode, attributes.size);
            break;
        case E4_S_IFLNK:
            read_link(inode);
            break;
        case E4_S_IFDIR:
            l = read_folder(inode, attributes.size);
    }

    e4_iunlock(inode);

    for (int i = 0; l && i < l->count; i++)
        if (l->entries[i].length > 2 || l->entries[i].name[0] != '.')
            walk(l->entries[i].ino, depth + 1);

    free(l);
    e4_iput(inode);
}

int LLVMFuzzerInitialize(int* argc, char*** argv) {
    e4_crc_init();

    e4h_log_level = -1;

    return 0;
}

int LLVMFuzzerTestOneInput(const uint8_t* data, size_t size) {
    struct e4_mount_opts options = { .readonly = true, .cache_mb = 2 };
    struct e4h_dev device = { .fd = -1, .mem_len = size, .sector = SECTOR, .readonly = true };
    struct e4_super* super;
    struct e4_statfs volume;
    uint8_t* image;

    if (size < 2048)
        return 0;

    image = malloc(size);
    super = (struct e4_super*)(image + 1024);
    device.mem = image;

    memcpy(image, data, size);

    if (size % 2 == 0)
        super->s_checksum = e4_crc32c(~0u, super, offsetof(struct e4_super, s_checksum));

    if (!e4_mount(&device, DEVICE_SIZE, SECTOR, &options, &fs, NULL, 0)) {
        e4_statfs(fs, &volume);

        budget = BUDGET;

        walk(E4_ROOT_INO, 0);
        e4_unmount(fs);
    }

    free(image);

    return 0;
}
