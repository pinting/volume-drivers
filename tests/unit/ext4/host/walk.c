// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Walks through all files. Each directory is read twice, once in a single call and once with one
// entry per call, and each entry is looked up by name. The results of all three have to be the
// same.

#define _GNU_SOURCE
#include <stdlib.h>
#include <string.h>

#include "e4walk.h"

#define DEEPEST 64

typedef struct {
    char* path;
    char* text;
} line;

static line* lines;
static size_t line_count;
static size_t line_capacity;

static void walk_folder(struct e4_inode* folder, const char* path, uint32_t parent, int depth);

static void add_line(const char* path, char* text) {
    if (line_count == line_capacity) {
        line_capacity = line_capacity ? line_capacity * 2 : 256;
        lines = realloc(lines, line_capacity * sizeof(*lines));
    }

    lines[line_count++] = (line){ .path = strdup(path), .text = text };
}

static int compare_lines(const void* a, const void* b) {
    return strcmp(((const line*)a)->path, ((const line*)b)->path);
}

void print_manifest(void) {
    if (line_count)
        qsort(lines, line_count, sizeof(*lines), compare_lines);

    // skip the leading /
    for (size_t i = 0; i < line_count; i++)
        printf("%s\n", lines[i].text + 1);
}

void free_manifest(void) {
    for (size_t i = 0; i < line_count; i++) {
        free(lines[i].path);
        free(lines[i].text);
    }

    free(lines);
}

static unsigned get_entry_type(uint16_t mode) {
    switch (mode & E4_S_IFMT) {
        case E4_S_IFREG:
            return E4_FT_REG_FILE;
        case E4_S_IFDIR:
            return E4_FT_DIR;
        case E4_S_IFLNK:
            return E4_FT_SYMLINK;
        case E4_S_IFCHR:
            return E4_FT_CHRDEV;
        case E4_S_IFBLK:
            return E4_FT_BLKDEV;
        case E4_S_IFIFO:
            return E4_FT_FIFO;
        case E4_S_IFSOCK:
            return E4_FT_SOCK;
        default:
            return E4_FT_UNKNOWN;
    }
}

static void describe_target(struct e4_inode* inode, const char* path, char* out, size_t size) {
    char target[4096];
    size_t length;
    int err;

    e4_ilock_shared(inode);

    err = e4_readlink(inode, target, sizeof(target), &length);

    e4_iunlock(inode);

    if (err)
        fail("%s: readlink: %s", path, e4_strerror(err));
    else
        snprintf(out, size, "->%.*s", (int)length, target);
}

static void describe(struct e4_inode* inode, const struct e4_attr* a, const char* path, char* out, size_t size) {
    strcpy(out, "-");

    if (a->encrypted) {
        strcpy(out, "encrypted");

        return;
    }

    switch (a->mode & E4_S_IFMT) {
        case E4_S_IFREG:
            describe_contents(inode, a->size, out);
            break;
        case E4_S_IFLNK:
            describe_target(inode, path, out, size);
            break;
        case E4_S_IFCHR:
        case E4_S_IFBLK:
            snprintf(out, size, "%u,%u", a->rdev_major, a->rdev_minor);
    }
}

static void visit(const char* path, const entry* e, uint32_t parent, int depth) {
    char contents[4200], attributes[8192];
    struct e4_inode* inode;
    struct e4_attr a;
    char* text;
    int err = e4_iget(fs, e->ino, &inode);

    if (err) {
        fail("%s: iget %u: %s", path, e->ino, e4_strerror(err));

        return;
    }

    e4_getattr(inode, &a);

    if (e->type != E4_FT_UNKNOWN && e->type != get_entry_type(a.mode))
        fail("%s: entry type %u, inode type %o", path, e->type, a.mode & E4_S_IFMT);

    describe(inode, &a, path, contents, sizeof(contents));
    describe_attributes(inode, path, attributes, sizeof(attributes));

    if (asprintf(&text, "%s\t%c\t%04o\t%u\t%u\t%u\t%llu\t%s\t%s\t%lld.%09u\t%u", path, get_type(a.mode),
                 a.mode & 07777, a.uid, a.gid, a.ino, (unsigned long long)a.size, contents, attributes,
                 (long long)a.mtime.sec, a.mtime.nsec, a.links) < 0)
        abort();

    add_line(path, text);

    if ((a.mode & E4_S_IFMT) == E4_S_IFDIR && !a.encrypted)
        walk_folder(inode, path, parent, depth + 1);

    e4_iput(inode);
}

static void read_one_by_one(struct e4_inode* folder, const char* path, size_t expected, listing* l) {
    l->limit = 1;

    for (size_t i = 0; i < expected + 4 && l->next != E4_COOKIE_EOF; i++) {
        uint64_t cookie = l->next;
        int err = read_entries(folder, cookie, l);

        if (err) {
            fail("%s: readdir from %llu: %s", path, (unsigned long long)cookie, e4_strerror(err));

            return;
        }

        if (!l->added)
            return;
    }
}

static int fail_at(void* context, const char* name, unsigned length, uint32_t ino, unsigned type, uint64_t next) {
    int* left = context;

    (void)name;
    (void)length;
    (void)ino;
    (void)type;
    (void)next;

    return (*left)-- > 0 ? 0 : E4_ERR_NOMEM;
}

// Checks that if the callback fails at one of the first entries, the caller gets to know about it. The
// driver would otherwise take this for the end of the directory.
static void check_failures(struct e4_inode* folder, const char* path, size_t count) {
    for (size_t at = 0; at < count && at < 4; at++) {
        int left = (int)at, err = e4_readdir(folder, 0, fail_at, &left);

        if (left < 0 && err != E4_ERR_NOMEM)
            fail("%s: readdir with an error at entry %zu: %s", path, at, e4_strerror(err));

        left = (int)at;
        err = e4_dir_scan(folder, fail_at, &left);

        if (left < 0 && err != E4_ERR_NOMEM)
            fail("%s: scan with an error at entry %zu: %s", path, at, e4_strerror(err));
    }
}

static void read_folder(struct e4_inode* folder, const char* path, listing* all) {
    listing single = { 0 };
    int err;

    e4_ilock_shared(folder);

    err = read_entries(folder, 0, all);

    if (err)
        fail("%s: readdir: %s", path, e4_strerror(err));

    read_one_by_one(folder, path, all->count, &single);
    check_failures(folder, path, all->count);
    e4_iunlock(folder);

    if (all->count)
        qsort(all->entries, all->count, sizeof(entry), compare_entries);

    if (single.count)
        qsort(single.entries, single.count, sizeof(entry), compare_entries);

    if (all->count != single.count)
        fail("%s: %zu entries read at once, %zu one by one", path, all->count, single.count);

    for (size_t i = 0; i < all->count && all->count == single.count; i++)
        if (compare_entries(&all->entries[i], &single.entries[i]) || all->entries[i].ino != single.entries[i].ino)
            fail("%s: entry %s differs when read one by one", path, all->entries[i].name);

    free(single.entries);
}

static void look_up_entry(struct e4_inode* folder, const char* path, const entry* e) {
    uint32_t ino = 0;
    unsigned type;
    int err;

    e4_ilock_shared(folder);

    err = e4_lookup(folder, e->name, e->length, &ino, &type);

    e4_iunlock(folder);

    if (err || ino != e->ino)
        fail("%s/%s: lookup gives %u (%s), readdir %u", path, e->name, err ? 0 : ino, e4_strerror(err), e->ino);
}

// Checks the entries for . and .., and returns whether this was one of them.
static bool check_dots(const entry* e, const char* path, const char* name, uint32_t ino) {
    if (strcmp(e->name, name))
        return false;

    if (e->ino != ino)
        fail("%s: %s is %u, not %u", path, name, e->ino, ino);

    return true;
}

static void walk_folder(struct e4_inode* folder, const char* path, uint32_t parent, int depth) {
    bool self = false, above = false;
    listing all = { 0 };

    if (depth > DEEPEST) {
        fail("%s: too deep", path);

        return;
    }

    read_folder(folder, path, &all);

    for (size_t i = 0; i < all.count; i++) {
        const entry* e = &all.entries[i];
        char full[8192];

        if (i && !compare_entries(e, e - 1))
            fail("%s: duplicate entry %s", path, e->name);

        if (check_dots(e, path, ".", e4_ino(folder))) {
            self = true;

            continue;
        }

        if (check_dots(e, path, "..", parent)) {
            above = true;

            continue;
        }

        look_up_entry(folder, path, e);

        if (depth == 0 && !strcmp(e->name, "lost+found"))
            continue;

        snprintf(full, sizeof(full), "%s/%s", path, e->name);
        visit(full, e, e4_ino(folder), depth);
    }

    if (!self || !above)
        fail("%s: missing . or ..", path);

    free(all.entries);
}

void walk(void) {
    struct e4_inode* root;
    int err = e4_iget(fs, E4_ROOT_INO, &root);

    if (err) {
        fail("root: %s", e4_strerror(err));

        return;
    }

    walk_folder(root, "", E4_ROOT_INO, 0);
    e4_iput(root);
}
