// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi
//
// The core under load from many threads, for ThreadSanitizer, the sanitizers and e2fsck:
// random operations on a few directories with a few names, so that the threads meet on the
// same inodes, blocks and log space all the time. Locking as the driver does it:
// - ns, shared: creates and unlinks (then the directory's lock, then the inode's);
//   exclusive: renames and links (the inodes' locks in ascending order)
// - reads, writes, attributes and listings: the one inode's lock
// Inodes are put without any lock.

#define _GNU_SOURCE
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "e4.h"
#include "e4_crc.h"
#include "ondisk.h"
#include "os_host.h"

#define DIRS 5
#define NAMES 24

static struct e4_fs *fs;
static pthread_rwlock_t ns = PTHREAD_RWLOCK_INITIALIZER;
static uint32_t dirs[DIRS];
static long bad;
static uint64_t deadline;
static bool shut;

struct thread {
    pthread_t t;
    unsigned id;
    uint64_t rnd;
    struct e4_inode *held[8];
    uint8_t *buf;
    long ops;
};

static uint32_t rnd(struct thread *t) {
    t->rnd ^= t->rnd << 13;
    t->rnd ^= t->rnd >> 7;
    t->rnd ^= t->rnd << 17;

    return (uint32_t)(t->rnd >> 16);
}

/* the errors the operations may meet: what another thread did, or a full volume */
static void check(const char *op, int err) {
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
        if (shut)
            return;
    }

    fprintf(stderr, "stress: %s: %s\n", op, e4_strerror(err));
    __atomic_add_fetch(&bad, 1, __ATOMIC_RELAXED);
}

static struct e4_inode *dir_get(struct thread *t, unsigned *which) {
    struct e4_inode *d;
    unsigned i = rnd(t) % DIRS;
    int err = e4_iget(fs, dirs[i], &d);

    if (err) {
        check("iget of a directory", err == E4_ERR_NOENT ? E4_ERR_CORRUPT : err);

        return NULL;
    }

    if (which)
        *which = i;

    return d;
}

static unsigned name_of(struct thread *t, char *out) {
    unsigned n = rnd(t) % NAMES;

    /* some long names, so that directories take several blocks */
    return (unsigned)sprintf(out, n % 3 ? "n%02u" : "n%02u-%0*d", n, n % 2 ? 180 : 90, 7);
}

/* finds an entry: the inode referenced */
static struct e4_inode *find(struct e4_inode *dir, const char *name, unsigned len) {
    uint32_t ino;
    unsigned type;
    struct e4_inode *in = NULL;

    e4_ilock_shared(dir);

    int err = e4_lookup(dir, name, len, &ino, &type);

    e4_iunlock(dir);

    if (!err) {
        /* it may have been deleted meanwhile */
        err = e4_iget(fs, ino, &in);

        if (err) {
            if (err != E4_ERR_CORRUPT)
                check("iget", err);

            return NULL;
        }
    } else
        check("lookup", err);

    return in;
}

/* the entry still is the inode (the driver's check under the directory's lock) */
static bool still(struct e4_inode *dir, const char *name, unsigned len, struct e4_inode *in) {
    uint32_t ino;
    unsigned type;

    return !e4_lookup(dir, name, len, &ino, &type) && ino == e4_ino(in);
}

static void op_create(struct thread *t) {
    struct e4_inode *dir = dir_get(t, NULL), *in;
    char name[256];
    unsigned len = name_of(t, name), k = rnd(t) % 10;
    struct e4_create_args a = {.mode = E4_S_IFREG | 0644, .uid = rnd(t) % 3, .gid = rnd(t) % 3};
    char target[200];

    if (!dir)
        return;

    if (k == 0)
        a.mode = E4_S_IFDIR | 0755;
    else if (k == 1) {
        a.mode = E4_S_IFLNK | 0777;

        memset(target, 'x', sizeof(target));

        a.target = target;
        a.target_len = rnd(t) % 2 ? 20 : 199;
    }

    pthread_rwlock_rdlock(&ns);
    e4_ilock_excl(dir);

    int err = e4_create(dir, name, len, &a, &in);

    e4_iunlock(dir);
    pthread_rwlock_unlock(&ns);
    check("create", err);

    if (!err)
        e4_iput(in);

    e4_iput(dir);
}

static void op_unlink(struct thread *t) {
    struct e4_inode *dir = dir_get(t, NULL), *in;
    char name[256];
    unsigned len = name_of(t, name);

    if (!dir)
        return;

    in = find(dir, name, len);

    if (in && in != dir) {
        pthread_rwlock_rdlock(&ns);
        e4_ilock_excl(dir);
        e4_ilock_excl(in);

        if (still(dir, name, len, in))
            check("unlink", e4_unlink(dir, name, len, in));

        e4_iunlock(in);
        e4_iunlock(dir);
        pthread_rwlock_unlock(&ns);

        /* sometimes it stays open, deleted */
        if (rnd(t) % 4 == 0) {
            unsigned h = rnd(t) % 8;
            struct e4_inode *x = t->held[h];
            t->held[h] = in;
            in = x;
        }
    }

    e4_iput(in);
    e4_iput(dir);
}

static void lock_sorted(struct e4_inode **v, unsigned *n) {
    /* each once, in ascending order */
    unsigned m = 0;

    for (unsigned i = 0; i < *n; i++) {
        bool dup = !v[i];

        for (unsigned j = 0; j < m && !dup; j++)
            dup = v[j] == v[i];

        if (!dup)
            v[m++] = v[i];
    }

    for (unsigned i = 1; i < m; i++)
        for (unsigned j = i; j && e4_ino(v[j - 1]) > e4_ino(v[j]); j--) {
            struct e4_inode *x = v[j];
            v[j] = v[j - 1];
            v[j - 1] = x;
        }

    for (unsigned i = 0; i < m; i++)
        e4_ilock_excl(v[i]);

    *n = m;
}

static void op_rename_or_link(struct thread *t, bool link) {
    struct e4_inode *d1 = dir_get(t, NULL), *d2 = dir_get(t, NULL), *in = NULL, *victim = NULL;
    char n1[256], n2[256];
    unsigned l1 = name_of(t, n1), l2 = name_of(t, n2);

    if (d1 && d2) {
        pthread_rwlock_wrlock(&ns);

        in = find(d1, n1, l1);
        victim = find(d2, n2, l2);

        if (in && in != victim && in != d1 && in != d2 && victim != d1 && victim != d2) {
            struct e4_attr a;
            struct e4_inode *v[4] = {d1, d2, in, victim};
            unsigned n = 4;

            lock_sorted(v, &n);
            e4_getattr(in, &a);

            if (link) {
                if ((a.mode & E4_S_IFMT) != E4_S_IFDIR)
                    check("link", e4_link(d2, n2, l2, in, victim));
            } else
                check("rename", e4_rename(d1, n1, l1, in, d2, n2, l2, victim, 0));

            while (n)
                e4_iunlock(v[--n]);
        }

        pthread_rwlock_unlock(&ns);
    }

    e4_iput(in);
    e4_iput(victim);
    e4_iput(d1);
    e4_iput(d2);
}

static struct e4_inode *any(struct thread *t) {
    unsigned k = rnd(t) % 12;
    struct e4_inode *in = NULL, *dir;
    char name[256];
    unsigned len;

    if (k < 8 && t->held[k]) {
        e4_iref(t->held[k]);

        return t->held[k];
    }

    dir = dir_get(t, NULL);

    if (dir) {
        len = name_of(t, name);
        in = find(dir, name, len);

        e4_iput(dir);
    }

    return in;
}

static bool is_file(struct e4_inode *in) {
    struct e4_attr a;

    e4_ilock_shared(in);
    e4_getattr(in, &a);
    e4_iunlock(in);

    return (a.mode & E4_S_IFMT) == E4_S_IFREG && !a.encrypted;
}

static void op_data(struct thread *t) {
    struct e4_inode *in = any(t);
    uint64_t off = rnd(t) % (rnd(t) % 4 ? 200000 : 3000000);
    size_t len = 1 + rnd(t) % (rnd(t) % 4 ? 9000 : 150000), done;

    if (!in)
        return;

    if (is_file(in)) {
        switch (rnd(t) % 10) {
        case 0:
            e4_ilock_excl(in);
            check("truncate", e4_truncate(in, rnd(t) % 3 ? off : 0));
            e4_iunlock(in);

            break;
        case 1:
            e4_ilock_excl(in);
            check("fallocate", e4_fallocate(in, off, len * 4, rnd(t) % 2 ? E4_FALLOC_KEEP_SIZE : 0));
            e4_iunlock(in);

            break;
        case 2:
            e4_ilock_excl(in);
            check("punch", e4_fallocate(in, off, len, E4_FALLOC_PUNCH | E4_FALLOC_KEEP_SIZE));
            e4_iunlock(in);

            break;
        case 3:
        case 4:
        case 5:
            e4_ilock_shared(in);
            check("read", e4_read(in, off, t->buf, len, &done));
            e4_iunlock(in);

            break;
        case 6:
            e4_ilock_excl(in);

            /* only what a direct write may have written: inside the size */
            {
                struct e4_attr a;

                e4_getattr(in, &a);

                if ((off & ~4095ull) + 4096 <= a.size)
                    check("mark written", e4_mark_written(in, off & ~4095ull, 4096));
            }

            e4_iunlock(in);

            break;
        default:
            memset(t->buf, (int)rnd(t), len);
            e4_ilock_excl(in);
            check("write", e4_write(in, off, t->buf, len, &done));
            e4_iunlock(in);
        }
    }

    e4_iput(in);
}

static int xa_count(void *ctx, int index, const char *name, unsigned len, uint32_t size) {
    (*(unsigned *)ctx)++;

    return 0;
}

static void op_meta(struct thread *t) {
    struct e4_inode *in = any(t);
    char name[16];
    unsigned nl = (unsigned)sprintf(name, "a%u", rnd(t) % 6), n = 0;
    static const size_t sizes[] = {1, 30, 200, 900, 3000, 9000};
    size_t vl = sizes[rnd(t) % 6], got;

    if (!in)
        return;

    switch (rnd(t) % 6) {
    case 0:
    case 1:
        /* few different values: they are shared */
        memset(t->buf, (int)(rnd(t) % 2), vl);
        e4_ilock_excl(in);
        check("xattr set", e4_xattr_set(in, E4_XATTR_INDEX_USER, name, nl, t->buf, vl, 0));
        e4_iunlock(in);

        break;
    case 2:
        e4_ilock_excl(in);
        check("xattr remove", e4_xattr_set(in, E4_XATTR_INDEX_USER, name, nl, NULL, 0, 0));
        e4_iunlock(in);

        break;
    case 3:
        e4_ilock_shared(in);
        check("xattr list", e4_xattr_list(in, xa_count, &n));
        check("xattr get", e4_xattr_get(in, E4_XATTR_INDEX_USER, name, nl, t->buf, 65536, &got));
        e4_iunlock(in);

        break;
    default: {
        struct e4_setattr sa = {.mask = E4_SET_MODE | E4_SET_UID | E4_SET_MTIME, .mode = 0600 | (rnd(t) & 077),
                                .uid = rnd(t) % 3};

        sa.mtime.sec = rnd(t);

        e4_ilock_excl(in);
        check("setattr", e4_setattr(in, &sa));
        e4_iunlock(in);
    }
    }

    e4_iput(in);
}

static int list_one(void *ctx, const char *name, unsigned len, uint32_t ino, unsigned type, uint64_t next) {
    struct e4_attr a;
    int64_t open_size;
    bool xattrs;
    struct e4_inode *in;

    (void)ctx;

    if (!e4_cached_attr(fs, ino, &a, &open_size, &xattrs) && !e4_iget(fs, ino, &in)) {
        if (e4_ilock_tryshared(in)) {
            e4_getattr(in, &a);
            e4_iunlock(in);
        }

        e4_iput(in);
    }

    return 0;
}

static void op_list(struct thread *t) {
    struct e4_inode *dir = dir_get(t, NULL);

    if (!dir)
        return;

    e4_ilock_shared(dir);
    check("readdir", e4_readdir(dir, 0, list_one, NULL));
    e4_iunlock(dir);
    e4_iput(dir);
}

static void *worker(void *ctx) {
    struct thread *t = ctx;

    while (e4_os_ticks_ms() < __atomic_load_n(&deadline, __ATOMIC_RELAXED) &&
           !__atomic_load_n(&bad, __ATOMIC_RELAXED)) {
        unsigned k = rnd(t) % 100;
        t->ops++;

        if (k < 18)
            op_create(t);
        else if (k < 32)
            op_unlink(t);
        else if (k < 38)
            op_rename_or_link(t, false);
        else if (k < 42)
            op_rename_or_link(t, true);
        else if (k < 70)
            op_data(t);
        else if (k < 85)
            op_meta(t);
        else if (k < 93)
            op_list(t);
        else if (k < 95)
            check("commit", e4_commit(fs));
        else if (k < 96)
            check("checkpoint", e4_checkpoint(fs));
        else if (k < 97) {
            struct e4_statfs s;

            e4_statfs(fs, &s);
            check("release frees", e4_release_frees(fs));
        } else if (k < 98) {
            if (!e4_reserve_clusters(fs, 3))
                e4_unreserve_clusters(fs, 3);
        } else {
            unsigned h = rnd(t) % 8;

            e4_iput(t->held[h]);

            t->held[h] = NULL;
        }
    }

    for (int i = 0; i < 8; i++)
        e4_iput(t->held[i]);

    return NULL;
}

/* the driver's tick: once a second there, often here */
static void *ticker(void *ctx) {
    while (e4_os_ticks_ms() < __atomic_load_n(&deadline, __ATOMIC_RELAXED) &&
           !__atomic_load_n(&bad, __ATOMIC_RELAXED)) {
        check("tick", e4_tick(fs));

        if (e4_commit_due(fs))
            check("commit", e4_commit(fs));

        e4_os_sleep_ms(20);
    }

    return ctx;
}

int e4h_stress(struct e4_fs *f, unsigned threads, unsigned seconds, unsigned seed, bool shutdown) {
    struct thread *t = calloc(threads, sizeof(*t));
    pthread_t tk;
    struct e4_inode *root;
    long ops = 0;
    int refused = 0;

    fs = f;
    shut = shutdown;

    if (e4_iget(fs, E4_ROOT_INO, &root))
        return 1;

    dirs[0] = E4_ROOT_INO;

    for (unsigned i = 1; i < DIRS; i++) {
        char name[16];
        struct e4_create_args a = {.mode = E4_S_IFDIR | 0755};
        struct e4_inode *d;

        sprintf(name, "stress%u", i);
        e4_ilock_excl(root);

        int err = e4_create(root, name, strlen(name), &a, &d);

        e4_iunlock(root);

        if (err) {
            fprintf(stderr, "stress: mkdir: %s\n", e4_strerror(err));

            return 1;
        }

        dirs[i] = e4_ino(d);

        e4_iput(d);
    }

    e4_iput(root);

    deadline = e4_os_ticks_ms() + seconds * 1000u;

    for (unsigned i = 0; i < threads; i++) {
        t[i].id = i;
        t[i].rnd = (seed * 1000003ull + i + 1) * 0x9E3779B97F4A7C15ull;
        t[i].buf = malloc(1 << 18);

        pthread_create(&t[i].t, NULL, worker, &t[i]);
    }

    pthread_create(&tk, NULL, ticker, NULL);

    if (shutdown) {
        /* in the middle of it: from then on every change is refused */
        e4_os_sleep_ms(seconds * 500u);

        int err = e4_shutdown(fs);

        if (err) {
            fprintf(stderr, "stress: shutdown: %s\n", e4_strerror(err));

            refused = 1;
        }

        __atomic_store_n(&deadline, 0, __ATOMIC_RELAXED);
    }

    for (unsigned i = 0; i < threads; i++) {
        pthread_join(t[i].t, NULL);
        free(t[i].buf);

        ops += t[i].ops;
    }

    pthread_join(tk, NULL);
    free(t);
    fprintf(stderr, "stress: %ld operations\n", ops);

    return bad || refused ? 1 : 0;
}
