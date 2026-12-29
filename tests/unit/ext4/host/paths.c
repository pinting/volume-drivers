// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Functions for directory entries and paths.

#define _GNU_SOURCE
#include <stdlib.h>
#include <string.h>

#include "e4walk.h"

char get_type(uint16_t mode) {
    switch (mode & E4_S_IFMT) {
        case E4_S_IFREG:
            return 'f';
        case E4_S_IFDIR:
            return 'd';
        case E4_S_IFLNK:
            return 'l';
        case E4_S_IFCHR:
            return 'c';
        case E4_S_IFBLK:
            return 'b';
        case E4_S_IFIFO:
            return 'p';
        case E4_S_IFSOCK:
            return 's';
        default:
            return '?';
    }
}

static int add_entry(void* context, const char* name, unsigned length, uint32_t ino, unsigned type, uint64_t next) {
    listing* l = context;
    entry* e;

    if (l->limit && l->added == l->limit)
        return 1;

    if (l->count == l->capacity) {
        l->capacity = l->capacity ? l->capacity * 2 : 64;
        l->entries = realloc(l->entries, l->capacity * sizeof(*l->entries));
    }

    e = &l->entries[l->count++];

    memcpy(e->name, name, length);

    e->name[length] = 0;
    e->length = length;
    e->ino = ino;
    e->type = type;

    l->next = next;
    l->added++;

    return 0;
}

// Appends the entries starting at the cookie, up to the listing's limit. The directory has to be
// locked.
int read_entries(struct e4_inode* folder, uint64_t cookie, listing* l) {
    l->added = 0;

    return e4_readdir(folder, cookie, add_entry, l);
}

int compare_entries(const void* a, const void* b) {
    const entry* x = a;
    const entry* y = b;
    int order = memcmp(x->name, y->name, x->length < y->length ? x->length : y->length);

    return order ? order : (int)x->length - (int)y->length;
}

static int find_child(struct e4_inode* folder, const char* name, struct e4_inode** out) {
    uint32_t ino;
    unsigned type;
    int err;

    e4_ilock_shared(folder);

    err = e4_lookup(folder, name, strlen(name), &ino, &type);

    e4_iunlock(folder);

    return err ? err : e4_iget(fs, ino, out);
}

int resolve(const char* path, struct e4_inode** out) {
    struct e4_inode* inode;
    char* copy;
    char* rest;
    int err = e4_iget(fs, E4_ROOT_INO, &inode);

    if (err)
        return err;

    copy = strdup(path);

    for (char* name = strtok_r(copy, "/", &rest); name; name = strtok_r(NULL, "/", &rest)) {
        struct e4_inode* folder = inode;

        err = find_child(folder, name, &inode);

        e4_iput(folder);

        if (err)
            break;
    }

    free(copy);

    if (!err)
        *out = inode;

    return err;
}

// Returns the directory containing a path, and the last part of the path.
int resolve_parent(const char* path, struct e4_inode** folder, const char** name) {
    const char* slash = strrchr(path, '/');
    char* parent;
    int err;

    *name = slash ? slash + 1 : path;
    parent = strndup(path, slash ? (size_t)(slash - path) : 0);
    err = resolve(parent, folder);

    free(parent);

    return err;
}
