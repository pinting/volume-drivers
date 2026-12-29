// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Operations that can be used in scripts, see script.c.

#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include "e4walk.h"

#define HELD_MAX 64
#define CHUNK (1 << 20)

typedef struct {
    const char* name;
    int arguments; // number of arguments required
    int (*run)(char** arguments); // missing arguments are NULL
} operation;

typedef struct {
    char* path;
    struct e4_inode* inode;
} held_inode;

typedef struct {
    struct e4_inode* inodes[4];
    int count;
} lock_set;

static held_inode held[HELD_MAX];

static uint64_t parse(const char* number) {
    return strtoull(number, NULL, 0);
}

static uint8_t get_byte(uint32_t seed, uint64_t offset) {
    uint32_t value = (uint32_t)(offset >> 2) * 2654435761u ^ seed * 40503u;

    return (uint8_t)(value >> (8 * (offset & 3)));
}

static void fill(uint8_t* data, size_t size, uint32_t seed, uint64_t offset) {
    for (size_t i = 0; i < size; i++)
        data[i] = get_byte(seed, offset + i);
}

// Locks each inode once. An invalid rename (a directory into itself, or onto its parent) refers to
// the same one twice, and the core's locks aren't recursive.
static lock_set lock_all(struct e4_inode* a, struct e4_inode* b, struct e4_inode* c, struct e4_inode* d) {
    struct e4_inode* const wanted[] = { a, b, c, d };
    lock_set locked = { 0 };

    for (size_t i = 0; i < COUNT(wanted); i++) {
        bool known = !wanted[i];

        for (int j = 0; j < locked.count; j++)
            known = known || locked.inodes[j] == wanted[i];

        if (known)
            continue;

        locked.inodes[locked.count++] = wanted[i];
        e4_ilock_excl(wanted[i]);
    }

    return locked;
}

static void unlock_all(lock_set* locked) {
    while (locked->count)
        e4_iunlock(locked->inodes[--locked->count]);
}

static int create(const char* path, const struct e4_create_args* arguments) {
    struct e4_inode* folder;
    struct e4_inode* inode;
    const char* name;
    int err = resolve_parent(path, &folder, &name);

    if (err)
        return err;

    e4_ilock_excl(folder);

    err = e4_create(folder, name, strlen(name), arguments, &inode);

    e4_iunlock(folder);
    e4_iput(folder);

    if (!err)
        e4_iput(inode);

    return err;
}

static int create_with_mode(const char* path, uint16_t type, const char* mode) {
    struct e4_create_args arguments = {
        .mode = type | (uint16_t)strtoul(mode, NULL, 8),
        .uid = 1000,
        .gid = 1000,
    };

    return create(path, &arguments);
}

static int make_folder(char** arguments) {
    return create_with_mode(arguments[0], E4_S_IFDIR, arguments[1]);
}

static int create_file(char** arguments) {
    return create_with_mode(arguments[0], E4_S_IFREG, arguments[1]);
}

static int create_link(char** arguments) {
    struct e4_create_args link = {
        .mode = E4_S_IFLNK | 0777,
        .uid = 1000,
        .gid = 1000,
        .target = arguments[1],
        .target_len = (unsigned)strlen(arguments[1]),
    };

    return create(arguments[0], &link);
}

static uint16_t parse_type(char letter) {
    switch (letter) {
        case 'c':
            return E4_S_IFCHR;
        case 'b':
            return E4_S_IFBLK;
        case 'p':
            return E4_S_IFIFO;
        default:
            return E4_S_IFSOCK;
    }
}

static int create_device(char** arguments) {
    struct e4_create_args device = {
        .mode = parse_type(arguments[1][0]) | 0644,
        .uid = 1000,
        .gid = 1000,
        .rdev_major = (uint32_t)atoi(arguments[2]),
        .rdev_minor = (uint32_t)atoi(arguments[3]),
    };

    return create(arguments[0], &device);
}

// A short write means that we hit a limit partway through, and the next call returns the reason.
static int write_fully(struct e4_inode* inode, uint64_t offset, const uint8_t* data, size_t size) {
    size_t done;

    for (size_t written = 0; written < size; written += done) {
        int err = e4_write(inode, offset + written, data + written, size - written, &done);

        if (err)
            return err;

        if (!done)
            return E4_ERR_IO;
    }

    return 0;
}

static int write_file(char** arguments) {
    uint64_t offset = parse(arguments[1]), end = offset + parse(arguments[2]);
    uint32_t seed = (uint32_t)parse(arguments[3]);
    struct e4_inode* inode;
    uint8_t* buffer;
    int err = resolve(arguments[0], &inode);

    if (err)
        return err;

    buffer = malloc(CHUNK + 1);

    e4_ilock_excl(inode);

    for (size_t size; offset < end && !err; offset += size) {
        // use an odd address on purpose, as the core has to be able to handle this
        uint8_t* data = buffer + (offset & 1);

        size = end - offset < CHUNK ? (size_t)(end - offset) : CHUNK;

        fill(data, size, seed, offset);

        err = write_fully(inode, offset, data, size);
    }

    e4_iunlock(inode);
    e4_iput(inode);
    free(buffer);

    return err;
}

static int truncate_file(char** arguments) {
    struct e4_inode* inode;
    int err = resolve(arguments[0], &inode);

    if (err)
        return err;

    e4_ilock_excl(inode);

    err = e4_truncate(inode, parse(arguments[1]));

    e4_iunlock(inode);
    e4_iput(inode);

    return err;
}

static int allocate(char** arguments) {
    struct e4_inode* inode;
    int err = resolve(arguments[0], &inode);

    if (err)
        return err;

    e4_ilock_excl(inode);

    err = e4_fallocate(inode, parse(arguments[1]), parse(arguments[2]), (unsigned)atoi(arguments[3]));

    e4_iunlock(inode);
    e4_iput(inode);

    return err;
}

static int add_name(char** arguments) {
    struct e4_inode* inode = NULL;
    struct e4_inode* folder = NULL;
    struct e4_inode* victim = NULL;
    const char* name;
    int err = resolve(arguments[0], &inode);

    if (!err)
        err = resolve_parent(arguments[1], &folder, &name);

    if (!err && arguments[2] && !strcmp(arguments[2], "replace"))
        err = resolve(arguments[1], &victim);

    if (!err) {
        lock_set locked = lock_all(folder, inode, victim, NULL);

        err = e4_link(folder, name, strlen(name), inode, victim);

        unlock_all(&locked);
    }

    e4_iput(inode);
    e4_iput(victim);
    e4_iput(folder);

    return err;
}

static int remove_name(char** arguments) {
    struct e4_inode* inode = NULL;
    struct e4_inode* folder = NULL;
    const char* name;
    int err = resolve_parent(arguments[0], &folder, &name);

    if (!err)
        err = resolve(arguments[0], &inode);

    if (!err) {
        lock_set locked = lock_all(folder, inode, NULL, NULL);

        err = e4_unlink(folder, name, strlen(name), inode);

        unlock_all(&locked);
    }

    e4_iput(inode);
    e4_iput(folder);

    return err;
}

static int resolve_victim(const char* path, struct e4_inode** victim) {
    int err = resolve(path, victim);

    return err == E4_ERR_NOENT ? 0 : err;
}

static int rename_entry(char** arguments) {
    unsigned flags = arguments[2] && !strcmp(arguments[2], "noreplace") ? E4_RENAME_NOREPLACE : 0;
    struct e4_inode* inode = NULL;
    struct e4_inode* victim = NULL;
    struct e4_inode* from = NULL;
    struct e4_inode* to = NULL;
    const char* old_name;
    const char* new_name;
    int err = resolve_parent(arguments[0], &from, &old_name);

    if (!err)
        err = resolve_parent(arguments[1], &to, &new_name);

    if (!err)
        err = resolve(arguments[0], &inode);

    if (!err)
        err = resolve_victim(arguments[1], &victim);

    if (!err) {
        lock_set locked = lock_all(from, to, inode, victim);

        err = e4_rename(from, old_name, strlen(old_name), inode, to, new_name, strlen(new_name), victim, flags);

        unlock_all(&locked);
    }

    e4_iput(inode);
    e4_iput(victim);
    e4_iput(from);
    e4_iput(to);

    return err;
}

static int parse_attribute(const char* full, const char** name) {
    static const struct {
        const char* prefix;
        int index;
    } kinds[] = {
        { "user.", E4_XATTR_INDEX_USER },
        { "trusted.", E4_XATTR_INDEX_TRUSTED },
        { "security.", E4_XATTR_INDEX_SECURITY },
        { "system.", E4_XATTR_INDEX_SYSTEM },
    };

    for (size_t i = 0; i < COUNT(kinds); i++) {
        size_t length = strlen(kinds[i].prefix);

        if (strncmp(full, kinds[i].prefix, length))
            continue;

        *name = full + length;

        return kinds[i].index;
    }

    *name = full;

    return E4_XATTR_INDEX_USER;
}

static int change_attribute(const char* path, const char* full_name, const void* value, size_t size) {
    struct e4_inode* inode;
    const char* name;
    int index = parse_attribute(full_name, &name);
    int err = resolve(path, &inode);

    if (err)
        return err;

    e4_ilock_excl(inode);

    err = e4_xattr_set(inode, index, name, strlen(name), value, size, 0);

    e4_iunlock(inode);
    e4_iput(inode);

    return err;
}

static int set_attribute(char** arguments) {
    size_t size = parse(arguments[2]);
    uint8_t* value = malloc(size + 1);
    int err;

    fill(value, size, (uint32_t)parse(arguments[3]), 0);

    err = change_attribute(arguments[0], arguments[1], value, size);

    free(value);

    return err;
}

static int remove_attribute(char** arguments) {
    return change_attribute(arguments[0], arguments[1], NULL, 0);
}

static int rename_attribute(char** arguments) {
    struct e4_inode* inode;
    const char *name, *to;
    int index = parse_attribute(arguments[1], &name);
    int err;

    if (parse_attribute(arguments[2], &to) != index)
        return E4_ERR_INVAL;

    err = resolve(arguments[0], &inode);

    if (err)
        return err;

    e4_ilock_excl(inode);

    err = e4_xattr_rename(inode, index, name, strlen(name), to, strlen(to));

    e4_iunlock(inode);
    e4_iput(inode);

    return err;
}

typedef struct {
    uint32_t count;
} found_names;

static int count_name(void* context, uint32_t directory, const char* name, unsigned length) {
    found_names* found = context;

    found->count++;

    return 0;
}

// Fails with NODATA if the number of names isn't as expected. It searches both with and without a
// directory to look in first.
static int count_names(char** arguments) {
    found_names found = { 0 };
    const struct e4_name_search search = { .found = count_name, .ctx = &found };
    struct e4_inode *inode, *hint = NULL;
    uint32_t hints[2] = { 0 };
    int err = resolve(arguments[0], &inode);

    if (err)
        return err;

    err = resolve(arguments[1], &hint);

    if (!err) {
        hints[1] = e4_ino(hint);
        err = e4_find_names(inode, hints, 2, &search);

        if (!err && found.count != parse(arguments[2]))
            err = E4_ERR_NODATA;

        found.count = 0;
    }

    if (!err)
        err = e4_find_names(inode, NULL, 0, &search);

    if (!err && found.count != parse(arguments[2]))
        err = E4_ERR_NODATA;

    if (hint)
        e4_iput(hint);

    e4_iput(inode);

    return err;
}

// Parses a file's Windows attributes, which are either a number or "none".
static uint32_t parse_dos(const char* text) {
    return strcmp(text, "none") ? (uint32_t)parse(text) | E4_DOS_KEPT : 0;
}

static int set_dos(char** arguments) {
    struct e4_inode* inode;
    int err = resolve(arguments[0], &inode);

    if (err)
        return err;

    e4_ilock_excl(inode);

    err = e4_dos_set(inode, parse_dos(arguments[1]));

    e4_iunlock(inode);
    e4_iput(inode);

    return err;
}

// Fails with NODATA if the file has different ones.
static int check_dos(char** arguments) {
    struct e4_attr attributes;
    struct e4_inode* inode;
    int err = resolve(arguments[0], &inode);

    if (err)
        return err;

    e4_getattr(inode, &attributes);
    e4_iput(inode);

    return attributes.dos == parse_dos(arguments[1]) ? 0 : E4_ERR_NODATA;
}

static int change(const char* path, const struct e4_setattr* attributes) {
    struct e4_inode* inode;
    int err = resolve(path, &inode);

    if (err)
        return err;

    e4_ilock_excl(inode);

    err = e4_setattr(inode, attributes);

    e4_iunlock(inode);
    e4_iput(inode);

    return err;
}

static int change_mode(char** arguments) {
    struct e4_setattr attributes = { .mask = E4_SET_MODE, .mode = (uint16_t)strtoul(arguments[1], NULL, 8) };

    return change(arguments[0], &attributes);
}

static int change_owner(char** arguments) {
    struct e4_setattr attributes = {
        .mask = E4_SET_UID | E4_SET_GID,
        .uid = (uint32_t)parse(arguments[1]),
        .gid = (uint32_t)parse(arguments[2]),
    };

    return change(arguments[0], &attributes);
}

static int change_time(char** arguments) {
    struct e4_setattr attributes = { .mask = E4_SET_MTIME };

    attributes.mtime.sec = strtoll(arguments[1], NULL, 0);
    attributes.mtime.nsec = (uint32_t)parse(arguments[2]);

    return change(arguments[0], &attributes);
}

static int change_project(char** arguments) {
    struct e4_setattr attributes = { .mask = E4_SET_PROJID, .projid = (uint32_t)parse(arguments[1]) };

    return change(arguments[0], &attributes);
}

static int turn_into_link(char** arguments) {
    struct e4_inode* inode = NULL;
    struct e4_inode* folder = NULL;
    const char* name;
    int err = resolve(arguments[0], &inode);

    if (!err)
        err = resolve_parent(arguments[0], &folder, &name);

    if (!err) {
        lock_set locked = lock_all(folder, inode, NULL, NULL);

        err = e4_make_symlink(folder, name, strlen(name), inode, arguments[1], strlen(arguments[1]));

        unlock_all(&locked);
    }

    e4_iput(inode);
    e4_iput(folder);

    return err;
}

static int hold(char** arguments) {
    struct e4_inode* inode;
    int err = resolve(arguments[0], &inode);

    if (err)
        return err;

    for (int i = 0; i < HELD_MAX; i++) {
        if (held[i].inode)
            continue;

        held[i] = (held_inode){ .path = strdup(arguments[0]), .inode = inode };

        return 0;
    }

    e4_iput(inode);

    return E4_ERR_NOSPC;
}

static void release(held_inode* h) {
    e4_iput(h->inode);
    free(h->path);

    *h = (held_inode){ 0 };
}

static int release_path(char** arguments) {
    for (int i = 0; i < HELD_MAX; i++) {
        if (!held[i].inode || strcmp(held[i].path, arguments[0]))
            continue;

        release(&held[i]);

        return 0;
    }

    return E4_ERR_NOENT;
}

void release_all(void) {
    for (int i = 0; i < HELD_MAX; i++)
        if (held[i].inode)
            release(&held[i]);
}

// Prints the next names of the script's only directory listing. Like that of a program, this
// carries on from where it was regardless of what has happened to the directory in between.
static int list(char** arguments) {
    static listing names;
    struct e4_inode* folder;
    size_t first = names.count;
    int err = resolve(arguments[0], &folder);

    if (err)
        return err;

    names.limit = parse(arguments[1]);

    e4_ilock_shared(folder);

    err = read_entries(folder, names.next, &names);

    e4_iunlock(folder);
    e4_iput(folder);

    for (size_t i = first; i < names.count; i++)
        printf("listed %s\n", names.entries[i].name);

    return err;
}

static int commit(char** arguments) {
    return e4_commit(fs);
}

static int lack_memory(char** arguments) {
    e4h_fail_alloc = (unsigned)parse(arguments[0]);
    e4h_fail_seed = (uint32_t)parse(arguments[1]);

    return 0;
}

static int crash(char** arguments) {
    _exit(0);
}

static int set_label(char** arguments) {
    const char* label = arguments[0] ? arguments[0] : "";

    return e4_set_label(fs, label, (unsigned)strlen(label));
}

int run_operation(char** words, int count) {
    static const operation operations[] = {
        { "mkdir", 2, make_folder },
        { "create", 2, create_file },
        { "symlink", 2, create_link },
        { "mknod", 4, create_device },
        { "write", 4, write_file },
        { "trunc", 2, truncate_file },
        { "falloc", 4, allocate },
        { "link", 2, add_name },
        { "unlink", 1, remove_name },
        { "rename", 2, rename_entry },
        { "setxattr", 4, set_attribute },
        { "rmxattr", 2, remove_attribute },
        { "mvxattr", 3, rename_attribute },
        { "names", 3, count_names },
        { "dos", 2, set_dos },
        { "isdos", 2, check_dos },
        { "chmod", 2, change_mode },
        { "chown", 3, change_owner },
        { "utime", 3, change_time },
        { "chproj", 2, change_project },
        { "mksym", 2, turn_into_link },
        { "hold", 1, hold },
        { "release", 1, release_path },
        { "list", 2, list },
        { "commit", 0, commit },
        { "nomem", 2, lack_memory },
        { "crash", 0, crash },
        { "label", 0, set_label },
    };

    for (size_t i = 0; i < COUNT(operations); i++) {
        if (strcmp(words[0], operations[i].name))
            continue;

        if (count > operations[i].arguments)
            return operations[i].run(words + 1);

        fprintf(stderr, "e4walk: %s needs %d arguments\n", words[0], operations[i].arguments);

        return E4_ERR_INVAL;
    }

    fprintf(stderr, "e4walk: unknown script command %s\n", words[0]);

    return E4_ERR_INVAL;
}
