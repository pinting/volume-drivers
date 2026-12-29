// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Stress test for the core with several threads, for use with ThreadSanitizer, the other sanitizers
// and e2fsck. It does random operations in a few directories using a few names, so that the threads
// constantly use the same inodes, blocks and log space. The locks are the same as in the driver:
//   creates, unlinks      names (shared), then the directory's lock, then the inode's
//   renames, links        names (exclusive), then the inodes' locks in ascending order
//   everything else       only the inode's lock
// Inodes are put without holding any locks.

#define _GNU_SOURCE
#include <pthread.h>
#include <stdlib.h>
#include <string.h>

#include "e4walk.h"

#define FOLDERS 5
#define NAMES 24
#define HELD 8
#define BUFFER_SIZE (1 << 18)
#define PAGE 4096

typedef struct {
    pthread_t thread;
    uint64_t random;
    struct e4_inode* held[HELD];
    uint8_t* buffer;
    long operations;
} worker;

typedef struct {
    int share; // in percent
    void (*run)(worker* w);
} operation;

typedef struct {
    struct e4_inode* folder;
    char text[256];
    unsigned length;
} name;

static pthread_rwlock_t names = PTHREAD_RWLOCK_INITIALIZER;
static uint32_t folders[FOLDERS];
static long failures;
static uint64_t deadline;
static bool shutting_down;

static uint32_t get_random(worker* w) {
    w->random ^= w->random << 13;
    w->random ^= w->random >> 7;
    w->random ^= w->random << 17;

    return (uint32_t)(w->random >> 16);
}

// Counts errors that can't be explained by another thread or a full volume.
static void check(const char* what, int err) {
    switch (err) {
        case 0:
        case E4_ERR_NOENT:
        case E4_ERR_EXIST:
        case E4_ERR_NOSPC:
        case E4_ERR_DQUOT:
        case E4_ERR_NOTEMPTY:
        case E4_ERR_ISDIR:
        case E4_ERR_NOTDIR:
        case E4_ERR_NODATA:
        case E4_ERR_RANGE:
        case E4_ERR_MLINK:
        case E4_ERR_FBIG:
        case E4_ERR_UNSUPP:
        case E4_ERR_PERM:
        case E4_ERR_INVAL:
            return;
        case E4_ERR_ROFS:
            if (shutting_down)
                return;
    }

    fprintf(stderr, "stress: %s: %s\n", what, e4_strerror(err));
    __atomic_add_fetch(&failures, 1, __ATOMIC_RELAXED);
}

static struct e4_inode* get_folder(worker* w) {
    struct e4_inode* folder;
    int err = e4_iget(fs, folders[get_random(w) % FOLDERS], &folder);

    if (!err)
        return folder;

    // none of these ever gets deleted
    check("iget of a folder", err == E4_ERR_NOENT ? E4_ERR_CORRUPT : err);

    return NULL;
}

// Chooses a directory and a name in it. Some names are long, so that directories need several
// blocks.
static bool choose_name(worker* w, name* n) {
    unsigned number = get_random(w) % NAMES;

    n->folder = get_folder(w);

    if (number % 3)
        n->length = (unsigned)sprintf(n->text, "n%02u", number);
    else
        n->length = (unsigned)sprintf(n->text, "n%02u-%0*d", number, number % 2 ? 180 : 90, 7);

    return n->folder;
}

static struct e4_inode* find(const name* n) {
    struct e4_inode* inode;
    uint32_t ino;
    unsigned type;
    int err;

    e4_ilock_shared(n->folder);

    err = e4_lookup(n->folder, n->text, n->length, &ino, &type);

    e4_iunlock(n->folder);

    if (err) {
        check("lookup", err);

        return NULL;
    }

    err = e4_iget(fs, ino, &inode);

    if (!err)
        return inode;

    // it might have been deleted in the meantime
    if (err != E4_ERR_CORRUPT)
        check("iget", err);

    return NULL;
}

// Returns whether the name still refers to this inode. The driver also checks this while holding
// the directory's lock.
static bool is_current(const name* n, struct e4_inode* inode) {
    uint32_t ino;
    unsigned type;

    return !e4_lookup(n->folder, n->text, n->length, &ino, &type) && ino == e4_ino(inode);
}

static void create(worker* w) {
    struct e4_create_args arguments = { .mode = E4_S_IFREG | 0644 };
    struct e4_inode* inode;
    unsigned kind = get_random(w) % 10;
    char target[200];
    name n;
    int err;

    if (!choose_name(w, &n))
        return;

    arguments.uid = get_random(w) % 3;
    arguments.gid = get_random(w) % 3;

    if (kind == 0)
        arguments.mode = E4_S_IFDIR | 0755;

    if (kind == 1) {
        memset(target, 'x', sizeof(target));

        arguments.mode = E4_S_IFLNK | 0777;
        arguments.target = target;
        arguments.target_len = get_random(w) % 2 ? 20 : 199;
    }

    pthread_rwlock_rdlock(&names);
    e4_ilock_excl(n.folder);

    err = e4_create(n.folder, n.text, n.length, &arguments, &inode);

    e4_iunlock(n.folder);
    pthread_rwlock_unlock(&names);
    check("create", err);

    if (!err)
        e4_iput(inode);

    e4_iput(n.folder);
}

static void remove_name(worker* w) {
    struct e4_inode* inode;
    name n;

    if (!choose_name(w, &n))
        return;

    inode = find(&n);

    if (inode && inode != n.folder) {
        pthread_rwlock_rdlock(&names);
        e4_ilock_excl(n.folder);
        e4_ilock_excl(inode);

        if (is_current(&n, inode))
            check("unlink", e4_unlink(n.folder, n.text, n.length, inode));

        e4_iunlock(inode);
        e4_iunlock(n.folder);
        pthread_rwlock_unlock(&names);
    }

    // sometimes keep a deleted inode open
    if (inode && inode != n.folder && get_random(w) % 4 == 0) {
        unsigned i = get_random(w) % HELD;
        struct e4_inode* old = w->held[i];

        w->held[i] = inode;
        inode = old;
    }

    e4_iput(inode);
    e4_iput(n.folder);
}

static int compare_inodes(const void* a, const void* b) {
    uint32_t x = e4_ino(*(struct e4_inode* const*)a);
    uint32_t y = e4_ino(*(struct e4_inode* const*)b);

    return x < y ? -1 : x > y;
}

// Locks each inode once in ascending order. Returns how many there are.
static int lock_all(struct e4_inode** inodes, int count) {
    int unique = 0;

    for (int i = 0; i < count; i++) {
        bool known = !inodes[i];

        for (int j = 0; j < unique; j++)
            known = known || inodes[j] == inodes[i];

        if (!known)
            inodes[unique++] = inodes[i];
    }

    qsort(inodes, unique, sizeof(*inodes), compare_inodes);

    for (int i = 0; i < unique; i++)
        e4_ilock_excl(inodes[i]);

    return unique;
}

static void move(const name* from, const name* to, struct e4_inode* inode, struct e4_inode* victim, bool link) {
    struct e4_inode* inodes[] = { from->folder, to->folder, inode, victim };
    int count = lock_all(inodes, COUNT(inodes));
    struct e4_attr attributes;

    e4_getattr(inode, &attributes);

    if (!link)
        check("rename", e4_rename(from->folder, from->text, from->length, inode, to->folder, to->text, to->length,
                                  victim, 0));
    else if ((attributes.mode & E4_S_IFMT) != E4_S_IFDIR)
        check("link", e4_link(to->folder, to->text, to->length, inode, victim));

    while (count)
        e4_iunlock(inodes[--count]);
}

static void rename_or_link(worker* w, bool link) {
    struct e4_inode* inode;
    struct e4_inode* victim;
    name from, to;

    if (!choose_name(w, &from))
        return;

    if (!choose_name(w, &to)) {
        e4_iput(from.folder);

        return;
    }

    pthread_rwlock_wrlock(&names);

    inode = find(&from);
    victim = find(&to);

    if (inode && inode != victim && inode != from.folder && inode != to.folder && victim != from.folder &&
        victim != to.folder)
        move(&from, &to, inode, victim, link);

    pthread_rwlock_unlock(&names);

    e4_iput(inode);
    e4_iput(victim);
    e4_iput(from.folder);
    e4_iput(to.folder);
}

static void rename_entry(worker* w) {
    rename_or_link(w, false);
}

static void add_link(worker* w) {
    rename_or_link(w, true);
}

// Returns either one of the open but deleted inodes, or one that has a name.
static struct e4_inode* get_inode(worker* w) {
    unsigned i = get_random(w) % 12;
    struct e4_inode* inode;
    name n;

    if (i < HELD && w->held[i]) {
        e4_iref(w->held[i]);

        return w->held[i];
    }

    if (!choose_name(w, &n))
        return NULL;

    inode = find(&n);

    e4_iput(n.folder);

    return inode;
}

static bool is_file(struct e4_inode* inode) {
    struct e4_attr attributes;

    e4_ilock_shared(inode);
    e4_getattr(inode, &attributes);
    e4_iunlock(inode);

    return (attributes.mode & E4_S_IFMT) == E4_S_IFREG && !attributes.encrypted;
}

// Only marks the part within the file size, as nothing else can have been written directly.
static void mark_written(struct e4_inode* inode, uint64_t offset) {
    struct e4_attr attributes;

    offset -= offset % PAGE;

    e4_getattr(inode, &attributes);

    if (offset + PAGE <= attributes.size)
        check("mark written", e4_mark_written(inode, offset, PAGE));
}

static void change_data(worker* w, struct e4_inode* inode, unsigned kind, uint64_t offset, size_t size) {
    size_t done;

    switch (kind) {
        case 0:
            check("truncate", e4_truncate(inode, get_random(w) % 3 ? offset : 0));
            break;
        case 1:
            check("fallocate", e4_fallocate(inode, offset, size * 4, get_random(w) % 2 ? E4_FALLOC_KEEP_SIZE : 0));
            break;
        case 2:
            check("punch", e4_fallocate(inode, offset, size, E4_FALLOC_PUNCH | E4_FALLOC_KEEP_SIZE));
            break;
        case 3:
            mark_written(inode, offset);
            break;
        default:
            memset(w->buffer, (int)get_random(w), size);
            check("write", e4_write(inode, offset, w->buffer, size, &done));
    }
}

static void use_data(worker* w) {
    struct e4_inode* inode = get_inode(w);
    uint64_t offset = get_random(w) % (get_random(w) % 4 ? 200000 : 3000000);
    size_t size = 1 + get_random(w) % (get_random(w) % 4 ? 9000 : 150000);
    unsigned kind = get_random(w) % 10;
    size_t done;

    if (!inode)
        return;

    if (is_file(inode) && kind >= 7) {
        e4_ilock_shared(inode);
        check("read", e4_read(inode, offset, w->buffer, size, &done));
        e4_iunlock(inode);
    } else if (is_file(inode)) {
        e4_ilock_excl(inode);
        change_data(w, inode, kind, offset, size);
        e4_iunlock(inode);
    }

    e4_iput(inode);
}

static int ignore_attribute(void* context, int index, const char* name, unsigned length, uint32_t size) {
    return 0;
}

static void read_attributes(worker* w, struct e4_inode* inode, const char* name, unsigned length) {
    size_t size;

    e4_ilock_shared(inode);
    check("xattr list", e4_xattr_list(inode, ignore_attribute, NULL));
    check("xattr get", e4_xattr_get(inode, E4_XATTR_INDEX_USER, name, length, w->buffer, 65536, &size));
    e4_iunlock(inode);
}

static void set_attribute(worker* w, struct e4_inode* inode, const char* name, unsigned length) {
    static const size_t sizes[] = { 1, 30, 200, 900, 3000, 9000 };
    size_t size = sizes[get_random(w) % COUNT(sizes)];

    // there are only two different values, as they get shared
    memset(w->buffer, (int)(get_random(w) % 2), size);
    e4_ilock_excl(inode);
    check("xattr set", e4_xattr_set(inode, E4_XATTR_INDEX_USER, name, length, w->buffer, size, 0));
    e4_iunlock(inode);
}

static void remove_attribute(struct e4_inode* inode, const char* name, unsigned length) {
    e4_ilock_excl(inode);
    check("xattr remove", e4_xattr_set(inode, E4_XATTR_INDEX_USER, name, length, NULL, 0, 0));
    e4_iunlock(inode);
}

static void rename_attribute(worker* w, struct e4_inode* inode, const char* name, unsigned length) {
    char to[32];
    unsigned to_length = (unsigned)sprintf(to, "a%u", get_random(w) % 6);

    e4_ilock_excl(inode);
    check("xattr rename", e4_xattr_rename(inode, E4_XATTR_INDEX_USER, name, length, to, to_length));
    e4_iunlock(inode);
}

static void change_inode(worker* w, struct e4_inode* inode) {
    struct e4_setattr attributes = {
        .mask = E4_SET_MODE | E4_SET_UID | E4_SET_MTIME,
        .mode = 0600 | (get_random(w) & 077),
        .uid = get_random(w) % 3,
        .mtime.sec = get_random(w),
    };

    e4_ilock_excl(inode);
    check("setattr", e4_setattr(inode, &attributes));
    e4_iunlock(inode);
}

static void use_attributes(worker* w) {
    struct e4_inode* inode = get_inode(w);
    char name[32];
    unsigned length = (unsigned)sprintf(name, "a%u", get_random(w) % 6);

    if (!inode)
        return;

    switch (get_random(w) % 7) {
        case 0:
        case 1:
            set_attribute(w, inode, name, length);
            break;
        case 4:
            rename_attribute(w, inode, name, length);
            break;
        case 2:
            remove_attribute(inode, name, length);
            break;
        case 3:
            read_attributes(w, inode, name, length);
            break;
        default:
            change_inode(w, inode);
    }

    e4_iput(inode);
}

static int look_at_entry(void* context, const char* name, unsigned length, uint32_t ino, unsigned type, uint64_t next) {
    struct e4_attr attributes;
    struct e4_inode* inode;
    struct e4_open_sizes open;
    bool xattrs;

    if (e4_cached_attr(fs, ino, &attributes, &open, &xattrs) || e4_iget(fs, ino, &inode))
        return 0;

    if (e4_ilock_tryshared(inode)) {
        e4_getattr(inode, &attributes);
        e4_iunlock(inode);
    }

    e4_iput(inode);

    return 0;
}

static void list(worker* w) {
    struct e4_inode* folder = get_folder(w);

    if (!folder)
        return;

    e4_ilock_shared(folder);
    check("readdir", e4_readdir(folder, 0, look_at_entry, NULL));
    e4_iunlock(folder);
    e4_iput(folder);
}

static void commit(worker* w) {
    check("commit", e4_commit(fs));
}

static void checkpoint(worker* w) {
    check("checkpoint", e4_checkpoint(fs));
}

static void release_frees(worker* w) {
    struct e4_statfs volume;

    e4_statfs(fs, &volume);
    check("release frees", e4_release_frees(fs));
}

static void reserve(worker* w) {
    if (!e4_reserve_clusters(fs, 3))
        e4_unreserve_clusters(fs, 3);
}

static void close_held(worker* w) {
    unsigned i = get_random(w) % HELD;

    e4_iput(w->held[i]);

    w->held[i] = NULL;
}

static bool is_running(void) {
    return e4_os_ticks_ms() < __atomic_load_n(&deadline, __ATOMIC_RELAXED) &&
           !__atomic_load_n(&failures, __ATOMIC_RELAXED);
}

static void run_random_operation(worker* w) {
    static const operation operations[] = {
        { 18, create },
        { 14, remove_name },
        { 6, rename_entry },
        { 4, add_link },
        { 28, use_data },
        { 15, use_attributes },
        { 8, list },
        { 2, commit },
        { 1, checkpoint },
        { 1, release_frees },
        { 1, reserve },
        { 2, close_held },
    };
    int number = (int)(get_random(w) % 100);

    for (size_t i = 0; i < COUNT(operations); i++) {
        number -= operations[i].share;

        if (number >= 0)
            continue;

        operations[i].run(w);

        return;
    }
}

static void* run_worker(void* context) {
    worker* w = context;

    for (; is_running(); w->operations++)
        run_random_operation(w);

    for (int i = 0; i < HELD; i++)
        e4_iput(w->held[i]);

    return NULL;
}

// Calls the core's timer function, which the driver does once a second. Here it's a lot more often.
static void* run_ticker(void* context) {
    while (is_running()) {
        check("tick", e4_tick(fs));

        if (e4_commit_due(fs))
            check("commit", e4_commit(fs));

        e4_os_sleep_ms(20);
    }

    return NULL;
}

static int create_folders(void) {
    struct e4_create_args arguments = { .mode = E4_S_IFDIR | 0755 };
    struct e4_inode* root;
    int err = e4_iget(fs, E4_ROOT_INO, &root);

    if (err)
        return err;

    folders[0] = E4_ROOT_INO;

    for (int i = 1; i < FOLDERS && !err; i++) {
        struct e4_inode* folder;
        char text[32];

        sprintf(text, "stress%d", i);
        e4_ilock_excl(root);

        err = e4_create(root, text, strlen(text), &arguments, &folder);

        e4_iunlock(root);

        if (err)
            break;

        folders[i] = e4_ino(folder);

        e4_iput(folder);
    }

    e4_iput(root);

    return err;
}

// Shuts down the volume while it's in use, after which all changes have to be refused.
static void shut_down(unsigned seconds) {
    int err;

    e4_os_sleep_ms(seconds * 500u);

    err = e4_shutdown(fs);

    if (err) {
        fprintf(stderr, "stress: shutdown: %s\n", e4_strerror(err));
        __atomic_add_fetch(&failures, 1, __ATOMIC_RELAXED);
    }

    __atomic_store_n(&deadline, 0, __ATOMIC_RELAXED);
}

int stress(unsigned threads, unsigned seconds, unsigned seed, bool shutdown) {
    worker* workers = calloc(threads, sizeof(*workers));
    pthread_t ticker;
    long operations = 0;
    int err = create_folders();

    if (err) {
        fprintf(stderr, "stress: mkdir: %s\n", e4_strerror(err));
        free(workers);

        return 1;
    }

    shutting_down = shutdown;
    deadline = e4_os_ticks_ms() + seconds * 1000u;

    for (unsigned i = 0; i < threads; i++) {
        workers[i].random = (seed * 1000003ull + i + 1) * 0x9E3779B97F4A7C15ull;
        workers[i].buffer = malloc(BUFFER_SIZE);

        pthread_create(&workers[i].thread, NULL, run_worker, &workers[i]);
    }

    pthread_create(&ticker, NULL, run_ticker, NULL);

    if (shutdown)
        shut_down(seconds);

    for (unsigned i = 0; i < threads; i++) {
        pthread_join(workers[i].thread, NULL);
        free(workers[i].buffer);

        operations += workers[i].operations;
    }

    pthread_join(ticker, NULL);
    free(workers);
    fprintf(stderr, "stress: %ld operations\n", operations);

    return failures ? 1 : 0;
}
