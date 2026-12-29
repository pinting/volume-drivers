// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// The operations. Each is 5 bytes of input, consisting of its number and four arguments. They use a
// small number of inodes, which stay open.

#include <stdio.h>
#include <string.h>

#include "ext4rw.h"

#define OPEN_MAX 12
#define BUFFER_SIZE (256 << 10)
#define PAGE 4096

typedef struct {
    struct e4_inode* inode; // inode of the first argument
    unsigned type; // type of the inode, 0 if it's encrypted
    unsigned place; // index in the list of open inodes
    unsigned other; // index of the inode of the second argument
    uint8_t c; // third argument
    uint8_t d; // fourth argument
    const char* name;
    unsigned length;
    uint64_t offset;
    size_t size;
} request;

typedef struct {
    int share; // how often it's chosen, out of 32
    unsigned type; // types of inodes that it can be used for, 0 for all
    void (*run)(const request* r);
} operation;

typedef struct {
    uint32_t inodes[OPEN_MAX];
    unsigned count;
} listing;

static struct e4_inode* opened[OPEN_MAX]; // the first entry is the root
static uint8_t buffer[BUFFER_SIZE];

bool open_root(void) {
    return !e4_iget(fs, E4_ROOT_INO, &opened[0]);
}

void close_all(void) {
    for (int i = 0; i < OPEN_MAX; i++) {
        e4_iput(opened[i]);

        opened[i] = NULL;
    }
}

static void keep(unsigned place, struct e4_inode* inode) {
    // leave the root open
    if (!place) {
        e4_iput(inode);

        return;
    }

    e4_iput(opened[place]);

    opened[place] = inode;
}

static unsigned get_type(struct e4_inode* inode) {
    struct e4_attr attributes;

    e4_getattr(inode, &attributes);

    return attributes.encrypted ? 0 : attributes.mode & E4_S_IFMT;
}

// Returns either a name used in the seed images or a new one. A long name is only valid until the
// next call that returns one.
static const char* get_name(unsigned number, unsigned* length) {
    static const char* const names[] = {
        "a", "d", "h", "frag", "l", "slow", "x", "big", "sparse", "new1", "new2", "n1", "n2long", "file", "..", "in",
        "D", "ea2", "e", "lost+found", "it", "id", "ix", "sub", "f", "cf", "CF", "K\xc3\xb6", "k\x6f\xcc\x88",
    };
    static char long_name[256];
    const char* name = names[number % COUNT(names)];

    // names in the directory with a hash tree, and new long ones
    if (number >= 128) {
        sprintf(long_name, "name-%03u-%0*d", number, (number & 3) == 3 ? 220 : 40, 0);

        name = long_name;
    }

    *length = (unsigned)strlen(name);

    return name;
}

static struct e4_inode* find(struct e4_inode* folder, const char* name, unsigned length) {
    struct e4_inode* inode;
    uint32_t ino;
    unsigned type;
    int err;

    e4_ilock_shared(folder);

    err = e4_lookup(folder, name, length, &ino, &type);

    e4_iunlock(folder);

    if (err || e4_iget(fs, ino, &inode))
        return NULL;

    return inode;
}

// Locks each inode once, and returns the number of inodes.
static int lock_all(struct e4_inode** inodes, int count) {
    int unique = 0;

    for (int i = 0; i < count; i++) {
        bool known = !inodes[i];

        for (int j = 0; j < unique; j++)
            known = known || inodes[j] == inodes[i];

        if (known)
            continue;

        inodes[unique++] = inodes[i];
        e4_ilock_excl(inodes[unique - 1]);
    }

    return unique;
}

static void unlock_all(struct e4_inode** inodes, int count) {
    while (count)
        e4_iunlock(inodes[--count]);
}

// Opens an inode by number, as when opening files by ID.
static void open_number(const uint8_t* input) {
    uint32_t ino = input[2] | (input[3] & 3) << 8;
    struct e4_inode* inode;
    int err = input[3] & 4 ? e4_iget_id(fs, ino, &inode) : e4_iget(fs, ino, &inode);

    if (!err)
        keep(input[1] % OPEN_MAX, inode);
}

static void write_everything(void) {
    struct e4_statfs volume;

    e4_checkpoint(fs);
    e4_release_frees(fs);
    e4_statfs(fs, &volume);
    e4_tick(fs);
}

static void look_up(const request* r) {
    struct e4_inode* inode = find(r->inode, r->name, r->length);

    if (inode)
        keep(r->other, inode);
}

static int add_entry(void* context, const char* name, unsigned length, uint32_t ino, unsigned type, uint64_t next) {
    listing* l = context;

    if (l->count < OPEN_MAX)
        l->inodes[l->count] = ino;

    return ++l->count >= 5000;
}

static void list(const request* r) {
    struct e4_inode* inode;
    listing l = { 0 };
    unsigned count;

    e4_ilock_shared(r->inode);
    e4_readdir(r->inode, r->d & 1 ? (uint64_t)r->c << 24 : 0, add_entry, &l);
    e4_iunlock(r->inode);

    count = l.count < OPEN_MAX ? l.count : OPEN_MAX;

    if (count && !e4_iget(fs, l.inodes[r->c % count], &inode))
        keep(r->other, inode);
}

static void read_contents(const request* r) {
    size_t done;

    e4_ilock_shared(r->inode);

    if (r->type == E4_S_IFREG)
        e4_read(r->inode, r->offset, buffer, r->size, &done);
    else if (r->type == E4_S_IFLNK)
        e4_readlink(r->inode, (char*)buffer, BUFFER_SIZE, &done);

    e4_iunlock(r->inode);
}

static void map_blocks(const request* r) {
    struct e4_map map;

    if (r->type != E4_S_IFREG && r->type != E4_S_IFDIR)
        return;

    e4_ilock_shared(r->inode);
    e4_bmap(r->inode, (uint32_t)r->offset, 1u + r->d, &map);
    e4_iunlock(r->inode);
}

static int read_attribute(void* context, int index, const char* name, unsigned length, uint32_t size) {
    size_t done;

    e4_xattr_get(context, index, name, length, buffer, size < BUFFER_SIZE ? size : BUFFER_SIZE, &done);

    return 0;
}

static void list_attributes(const request* r) {
    e4_ilock_shared(r->inode);
    e4_xattr_list(r->inode, read_attribute, r->inode);
    e4_iunlock(r->inode);
}

static void set_attribute(const request* r) {
    static const char* const names[] = { "x1", "x30", "big", "small", "i", "x400", "x0" };
    static const unsigned sizes[] = { 1, 20, 60, 300, 900, 1500, 3500, 20000 };
    const char* name = names[r->c % COUNT(names)];
    int index = r->c & 16 ? E4_XATTR_INDEX_SECURITY : E4_XATTR_INDEX_USER;
    unsigned size = sizes[r->d % COUNT(sizes)];
    bool remove = r->d & 8;

    memset(buffer, r->c, size);
    e4_ilock_excl(r->inode);
    e4_xattr_set(r->inode, index, name, (unsigned)strlen(name), remove ? NULL : buffer, remove ? 0 : size, 0);
    e4_iunlock(r->inode);
}

static void write_data(const request* r) {
    size_t done;

    memset(buffer, r->d, r->size);
    e4_ilock_excl(r->inode);
    e4_write(r->inode, r->offset, buffer, r->size, &done);
    e4_iunlock(r->inode);
}

static void truncate_file(const request* r) {
    e4_ilock_excl(r->inode);
    e4_truncate(r->inode, r->d & 1 ? r->offset : r->c);
    e4_iunlock(r->inode);
}

static void allocate(const request* r) {
    static const unsigned modes[] = {
        0, E4_FALLOC_KEEP_SIZE, E4_FALLOC_PUNCH | E4_FALLOC_KEEP_SIZE, E4_FALLOC_ZERO,
    };

    e4_ilock_excl(r->inode);
    e4_fallocate(r->inode, r->offset, r->size, modes[r->c % COUNT(modes)]);
    e4_iunlock(r->inode);
}

// Only marks the part that a direct write could have written, i.e. the part before the end of the
// file.
static void mark_written(const request* r) {
    uint64_t offset = r->offset - r->offset % PAGE;
    struct e4_attr attributes;

    e4_ilock_excl(r->inode);
    e4_getattr(r->inode, &attributes);

    if (offset + PAGE <= attributes.size)
        e4_mark_written(r->inode, offset, PAGE);

    e4_iunlock(r->inode);
}

// Makes the directory grow until it gets a hash tree.
static void create_many(const request* r, const struct e4_create_args* arguments) {
    for (unsigned i = 0; i < 60; i++) {
        struct e4_inode* inode;
        char name[256];
        unsigned length = (unsigned)sprintf(name, "grow%u-%u-%0*d", r->c, i, i % 3 ? 20 : 150, 0);

        if (e4_create(r->inode, name, length, arguments, &inode))
            return;

        e4_iput(inode);
    }
}

static void create(const request* r) {
    static const uint16_t modes[] = {
        E4_S_IFREG | 0644, E4_S_IFDIR | 0755, E4_S_IFLNK | 0777, E4_S_IFREG | 0600,
    };
    struct e4_create_args arguments = {
        .mode = modes[r->d % COUNT(modes)],
        .uid = r->d,
        .gid = 1,
        .target = (const char*)buffer,
        .target_len = r->d & 4 ? 30 : 200,
    };
    struct e4_inode* inode;
    int err;

    memset(buffer, 'x', 200);
    e4_ilock_excl(r->inode);

    if ((r->d & 0xF8) == 0xF8)
        create_many(r, &arguments);

    err = e4_create(r->inode, r->name, r->length, &arguments, &inode);

    e4_iunlock(r->inode);

    if (!err)
        keep(r->other, inode);
}

static void remove_name(const request* r) {
    struct e4_inode* inode;

    if (!strcmp(r->name, ".."))
        return;

    inode = find(r->inode, r->name, r->length);

    if (inode && inode != r->inode) {
        struct e4_inode* inodes[] = { r->inode, inode };
        int count = lock_all(inodes, COUNT(inodes));

        e4_unlink(r->inode, r->name, r->length, inode);
        unlock_all(inodes, count);
    }

    e4_iput(inode);
}

static void rename_or_link(const request* r, bool link) {
    struct e4_inode* folder = opened[r->other];
    struct e4_inode* inode;
    struct e4_inode* victim;
    const char* new_name;
    char old_name[256];
    unsigned new_length;

    memcpy(old_name, r->name, r->length + 1);

    new_name = get_name(r->d, &new_length);

    if (!folder || get_type(folder) != E4_S_IFDIR || !strcmp(old_name, "..") || !strcmp(new_name, ".."))
        return;

    inode = find(r->inode, old_name, r->length);
    victim = find(folder, new_name, new_length);

    if (inode && inode != r->inode && inode != folder && inode != victim && victim != r->inode && victim != folder) {
        struct e4_inode* inodes[] = { r->inode, folder, inode, victim };
        bool is_folder = get_type(inode) == E4_S_IFDIR;
        int count = lock_all(inodes, COUNT(inodes));

        if (!link)
            e4_rename(r->inode, old_name, r->length, inode, folder, new_name, new_length, victim, 0);
        else if (!is_folder)
            e4_link(folder, new_name, new_length, inode, victim);

        unlock_all(inodes, count);
    }

    e4_iput(inode);
    e4_iput(victim);
}

static void rename_entry(const request* r) {
    rename_or_link(r, false);
}

static void add_link(const request* r) {
    rename_or_link(r, true);
}

static void change_inode(const request* r) {
    struct e4_setattr attributes = {
        .mask = r->c | (r->d & 1) << 8,
        .mode = 0640,
        .uid = r->d,
        .gid = 2,
        .projid = r->d,
        .flags = r->d,
    };

    e4_ilock_excl(r->inode);
    e4_setattr(r->inode, &attributes);
    e4_iunlock(r->inode);
}

// Turns a file into a symbolic link, as the driver does for files with a reparse point.
static void turn_into_link(const request* r) {
    struct e4_inode* inode = find(r->inode, r->name, r->length);
    struct e4_attr attributes;

    if (!inode)
        return;

    e4_getattr(inode, &attributes);

    if (inode != r->inode && get_type(inode) == E4_S_IFREG && !attributes.size) {
        struct e4_inode* inodes[] = { r->inode, inode };
        int count = lock_all(inodes, COUNT(inodes));

        e4_make_symlink(r->inode, r->name, r->length, inode, "target/of/link", 14);
        unlock_all(inodes, count);
    }

    e4_iput(inode);
}

static void reserve(const request* r) {
    if (!e4_reserve_clusters(fs, r->d))
        e4_unreserve_clusters(fs, r->d);

    if (r->d == 7)
        e4_set_label(fs, "label", 5);
}

static void do_rare_things(const request* r) {
    struct e4_attr attributes;
    struct e4_open_sizes open;
    bool xattrs;

    if (r->c < 40 && r->type == E4_S_IFDIR)
        turn_into_link(r);
    else if (r->c < 60)
        reserve(r);
    else if (r->c < 120)
        e4_cached_attr(fs, e4_ino(r->inode), &attributes, &open, &xattrs);
    else
        keep(r->place, NULL);
}

static uint64_t get_offset(const uint8_t* input) {
    uint64_t offset = (uint64_t)input[2] * input[3] * 97;

    if (input[4] & 0x80)
        offset += (uint64_t)input[3] << (input[4] & 31);

    return offset;
}

void run_operation(const uint8_t* input) {
    static const operation operations[] = {
        { 3, E4_S_IFDIR, look_up },
        { 2, E4_S_IFDIR, list },
        { 2, 0, read_contents },
        { 1, 0, map_blocks },
        { 1, 0, list_attributes },
        { 2, 0, set_attribute },
        { 4, E4_S_IFREG, write_data },
        { 2, E4_S_IFREG, truncate_file },
        { 2, E4_S_IFREG, allocate },
        { 1, E4_S_IFREG, mark_written },
        { 3, E4_S_IFDIR, create },
        { 2, E4_S_IFDIR, remove_name },
        { 1, E4_S_IFDIR, rename_entry },
        { 1, E4_S_IFDIR, add_link },
        { 1, 0, change_inode },
        { 1, 0, do_rare_things },
    };
    int number = input[0] % 32;
    request r = {
        .inode = opened[input[1] % OPEN_MAX],
        .place = input[1] % OPEN_MAX,
        .other = input[2] % OPEN_MAX,
        .c = input[3],
        .d = input[4],
        .offset = get_offset(input),
        .size = (size_t)(input[4] & 0x7F) * 331 + 1,
    };

    switch (number) {
        case 0:
            open_number(input);
            return;
        case 1:
            e4_commit(fs);
            return;
        case 2:
            write_everything();
            return;
    }

    if (!r.inode)
        return;

    r.type = get_type(r.inode);
    r.name = get_name(r.c, &r.length);
    number -= 3;

    for (size_t i = 0; i < COUNT(operations); i++) {
        number -= operations[i].share;

        if (number >= 0)
            continue;

        if (!operations[i].type || operations[i].type == r.type)
            operations[i].run(&r);

        return;
    }
}
