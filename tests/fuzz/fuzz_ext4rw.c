/* SPDX-License-Identifier: GPL-2.0-or-later
 * Copyright (C) 2026 Dénes Tornyi */

/* libFuzzer target for WinExt4's core on damaged file systems that are written to: the
 * input picks one of the seed images ($E4_SEEDS, made by mkfs.ext4 and e4walk), patches
 * some words of its metadata, mounts it read-write and runs a list of operations on it, as
 * the driver would call them. (fuzz_ext4 mutates whole images, which it only reads.)
 *
 * Input: seed, flags, number of patches n, n patches of 7 bytes (where: 2, how: 1, value: 4),
 * operations of 5 bytes (which: 1, arguments: 4). Flags: 1 4 KiB sectors, 2 no discard, 4 a
 * shutdown at the end, 0x80 allocations fail at random (0x40: the mount's too). Built with csum.c's checks off, see
 * run_fuzz.sh. */

#include <dirent.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "e4.h"
#include "e4_crc.h"
#include "ondisk.h"
#include "os_host.h"

#define MAX_SEEDS 64
#define POOL 12

struct seed {
    uint8_t *data;
    size_t size;
    uint32_t *words; /* offsets of the words of its metadata */
    unsigned n;
};
static struct seed seeds[MAX_SEEDS];
static unsigned nseeds;

static struct e4_fs *fs;
static struct e4_inode *pool[POOL];
static uint8_t *image, *buf;
static size_t image_cap;
#define BUF (256 << 10)

static int cmp_name(const struct dirent **a, const struct dirent **b) {
    return strcmp((*a)->d_name, (*b)->d_name);
}

int LLVMFuzzerInitialize(int *argc, char ***argv) {
    const char *dir = getenv("E4_SEEDS");
    struct dirent **list;

    (void)argc;
    (void)argv;

    int n = dir ? scandir(dir, &list, NULL, cmp_name) : -1;

    if (n < 0) {
        fprintf(stderr, "E4_SEEDS isn't a directory of images\n");
        exit(2);
    }

    for (int i = 0; i < n; i++) {
        char path[4096];
        const char *dot = strrchr(list[i]->d_name, '.');

        if (!dot || strcmp(dot, ".img") || nseeds == MAX_SEEDS)
            continue;

        snprintf(path, sizeof(path), "%s/%s", dir, list[i]->d_name);

        FILE *f = fopen(path, "rb");

        if (!f)
            exit(2);

        struct seed *s = &seeds[nseeds++];

        fseek(f, 0, SEEK_END);

        s->size = (size_t)ftell(f);

        rewind(f);

        s->data = malloc(s->size);
        s->words = malloc(s->size + 16);

        if (fread(s->data, 1, s->size, f) != s->size)
            exit(2);

        fclose(f);

        /* what isn't zero, or is next to it, but not the long runs of 0xFF of the bitmaps */
        for (size_t o = 0; o + 12 <= s->size; o += 4) {
            uint32_t w[3];

            memcpy(w, s->data + (o ? o - 4 : 0), 12);

            if ((w[0] | w[1] | w[2]) && !(w[0] == ~0u && w[1] == ~0u && w[2] == ~0u))
                s->words[s->n++] = (uint32_t)o;
        }

        if (s->size > image_cap)
            image_cap = s->size;
    }

    for (int i = 0; i < n; i++)
        free(list[i]);

    free(list);

    image = malloc(image_cap);
    buf = malloc(BUF);

    e4_crc_init();

    e4h_log_level = -1;
    e4h_no_sleep = true;

    return 0;
}

static uint32_t rd32(const uint8_t *p) {
    uint32_t v;

    memcpy(&v, p, 4);

    return v;
}

static void patch(const struct seed *s, const uint8_t *p) {
    static const uint32_t odd[] = {0, 1, 0xFFFFFFFF, 0x7FFFFFFF, 0x80000000, 0xFFFF, 0x8000, 0x7FFF, 0xFF, 0x80, 2, 8,
                                   11, 0x10000, 1024, 4096};

    unsigned where = p[0] | p[1] << 8, how = p[2];
    uint32_t v = rd32(p + 3), off;

    /* the superblock and the first descriptors get a quarter each of the patches */
    if (where < 0x2000)
        off = 1024 + where % 1024;
    else if (where < 0x3000)
        off = 2048 + where % 2048;
    else
        off = s->words[((uint32_t)where * 7919u + (uint32_t)(how >> 5) * 65537u) % s->n] + (how >> 3 & 3);

    unsigned len = 1u << (how & 3);

    if (how & 4)
        v = odd[v % 16];

    if (len == 8) { /* a word from somewhere else */
        uint32_t from = s->words[v % s->n];
        len = 4;
        v = rd32(image + from);
    }

    if (off + len <= s->size)
        memcpy(image + off, &v, len);
}

static const char *const names[] = {"a",  "d",      "h",    "frag", "l",  "slow", "x",   "big", "sparse", "new1",
                                    "new2",
                                    "n1", "n2long", "file", "..",   "in", "D",    "ea2", "e",   "lost+found",
                                    "it", "id",     "ix",   "sub",  "f",  "cf",   "CF",  "K\xc3\xb6",  "k\x6f\xcc\x88"};
static char namebuf[256];
static const char *name_of(unsigned i, unsigned *len) {
    if (i >= 128) { /* the htree directory's names, and long new ones */
        *len = (unsigned)sprintf(namebuf, "name-%03u-%0*d", i, (i & 3) == 3 ? 220 : 40, 0);

        return namebuf;
    }

    const char *n = names[i % (sizeof(names) / sizeof(names[0]))];
    *len = (unsigned)strlen(n);

    return n;
}

static void put(unsigned i, struct e4_inode *in) {
    if (!i) { /* the root stays */
        e4_iput(in);

        return;
    }

    e4_iput(pool[i]);

    pool[i] = in;
}

static unsigned type_of(struct e4_inode *in) {
    struct e4_attr a;

    e4_getattr(in, &a);

    return a.encrypted ? 0 : a.mode & E4_S_IFMT;
}

static struct e4_inode *find(struct e4_inode *dir, const char *n, unsigned len) {
    uint32_t ino;
    unsigned type;
    struct e4_inode *in;

    e4_ilock_shared(dir);

    int err = e4_lookup(dir, n, len, &ino, &type);

    e4_iunlock(dir);

    if (err || e4_iget(fs, ino, &in))
        return NULL;

    return in;
}

static unsigned listed;
static int fill(void *ctx, const char *name, unsigned len, uint32_t ino, unsigned type, uint64_t next) {
    uint32_t *inos = ctx;

    (void)name;
    (void)len;
    (void)type;
    (void)next;

    if (listed < POOL)
        inos[listed] = ino;

    return ++listed >= 5000;
}

static int nop_xattr(void *ctx, int index, const char *name, unsigned len, uint32_t vsize) {
    struct e4_inode *in = ctx;
    size_t vl;

    e4_xattr_get(in, index, name, len, buf, vsize < BUF ? vsize : BUF, &vl);

    return 0;
}

static void lock_all(struct e4_inode **v, unsigned *n) {
    unsigned m = 0;

    for (unsigned i = 0; i < *n; i++) {
        bool dup = !v[i];

        for (unsigned j = 0; j < m && !dup; j++)
            dup = v[j] == v[i];

        if (!dup)
            v[m++] = v[i];
    }

    for (unsigned i = 0; i < m; i++)
        e4_ilock_excl(v[i]);

    *n = m;
}

static void op(const uint8_t *p) {
    unsigned a = p[1] % POOL, b = p[2] % POOL, len, len2;
    struct e4_inode *in = pool[a], *in2;
    unsigned t = in ? type_of(in) : 0;
    const char *n = name_of(p[3], &len);
    uint64_t off = (uint64_t)p[2] * p[3] * 97 + (p[4] & 0x80 ? (uint64_t)p[3] << (p[4] & 31) : 0);
    size_t done, sz = (size_t)(p[4] & 0x7F) * 331 + 1;
    char tmp[256];

    if (p[0] % 32 == 0) { /* by number, as files are opened by ID */
        if (!(p[3] & 4 ? e4_iget_id : e4_iget)(fs, p[2] | (p[3] & 3) << 8, &in2))
            put(a, in2);

        return;
    }

    if (p[0] % 32 == 1) {
        e4_commit(fs);

        return;
    }

    if (p[0] % 32 == 2) {
        struct e4_statfs st;

        e4_checkpoint(fs);
        e4_release_frees(fs);
        e4_statfs(fs, &st);
        e4_tick(fs);

        return;
    }

    if (!in)
        return;

    switch (p[0] % 32) {
    case 3: case 4: case 5: /* lookups */
        if (t == E4_S_IFDIR && (in2 = find(in, n, len)))
            put(b, in2);

        break;
    case 6: case 7: /* listing */
        if (t == E4_S_IFDIR) {
            uint32_t inos[POOL];
            listed = 0;

            e4_ilock_shared(in);
            e4_readdir(in, p[4] & 1 ? (uint64_t)p[3] << 24 : 0, fill, inos);
            e4_iunlock(in);

            if (listed && !e4_iget(fs, inos[p[3] % (listed < POOL ? listed : POOL)], &in2))
                put(b, in2);
        }

        break;
    case 8: case 9:
        if (t == E4_S_IFREG) {
            e4_ilock_shared(in);
            e4_read(in, off, buf, sz, &done);
            e4_iunlock(in);
        } else if (t == E4_S_IFLNK) {
            e4_ilock_shared(in);
            e4_readlink(in, (char *)buf, BUF, &done);
            e4_iunlock(in);
        }

        break;
    case 10: {
        struct e4_map m;

        e4_ilock_shared(in);

        if (t == E4_S_IFREG || t == E4_S_IFDIR)
            e4_bmap(in, (uint32_t)off, 1u + p[4], &m);

        e4_iunlock(in);

        break;
    }
    case 11:
        e4_ilock_shared(in);
        e4_xattr_list(in, nop_xattr, in);
        e4_iunlock(in);

        break;
    case 12: case 13: {
        static const unsigned sizes[] = {1, 20, 60, 300, 900, 1500, 3500, 20000};

        memset(buf, p[3], sizes[p[4] % 8]);

        static const char *const xn[] = {"x1", "x30", "big", "small", "i", "x400", "x0"};

        sprintf(tmp, "%s", xn[p[3] % 7]);
        e4_ilock_excl(in);
        e4_xattr_set(in, p[3] & 16 ? E4_XATTR_INDEX_SECURITY : E4_XATTR_INDEX_USER, tmp, (unsigned)strlen(tmp),
                     p[4] & 8 ? NULL : buf, p[4] & 8 ? 0 : sizes[p[4] % 8], 0);

        e4_iunlock(in);

        break;
    }
    case 14: case 15: case 16: case 17:
        if (t == E4_S_IFREG) {
            memset(buf, p[4], sz);
            e4_ilock_excl(in);
            e4_write(in, off, buf, sz, &done);
            e4_iunlock(in);
        }

        break;
    case 18: case 19:
        if (t == E4_S_IFREG) {
            e4_ilock_excl(in);
            e4_truncate(in, p[4] & 1 ? off : p[3]);
            e4_iunlock(in);
        }

        break;
    case 20: case 21:
        if (t == E4_S_IFREG) {
            static const unsigned modes[] = {0, E4_FALLOC_KEEP_SIZE, E4_FALLOC_PUNCH | E4_FALLOC_KEEP_SIZE,
                                             E4_FALLOC_ZERO};

            e4_ilock_excl(in);
            e4_fallocate(in, off, sz, modes[p[3] & 3]);
            e4_iunlock(in);
        }

        break;
    case 22:
        if (t == E4_S_IFREG) {
            struct e4_attr at;

            e4_ilock_excl(in);
            e4_getattr(in, &at);

            off &= ~4095ull;

            if (off + 4096 <= at.size)
                e4_mark_written(in, off, 4096);

            e4_iunlock(in);
        }

        break;
    case 23: case 24: case 25:
        if (t == E4_S_IFDIR) {
            static const unsigned modes[] = {E4_S_IFREG | 0644, E4_S_IFDIR | 0755, E4_S_IFLNK | 0777,
                                             E4_S_IFREG | 0600};

            struct e4_create_args ca = {.mode = (uint16_t)modes[p[4] & 3], .uid = p[4], .gid = 1};

            memset(buf, 'x', 200);

            ca.target = (const char *)buf;
            ca.target_len = p[4] & 4 ? 30 : 200;

            e4_ilock_excl(in);

            /* sometimes many of them: the directory grows, and becomes a hash tree */
            for (unsigned i = 0; (p[4] & 0xF8) == 0xF8 && i < 60; i++) {
                int l = sprintf(tmp, "grow%u-%u-%0*d", p[3], i, i % 3 ? 20 : 150, 0);

                if (e4_create(in, tmp, (unsigned)l, &ca, &in2))
                    break;

                e4_iput(in2);
            }

            int err = e4_create(in, n, len, &ca, &in2);

            e4_iunlock(in);

            if (!err)
                put(b, in2);
        }

        break;
    case 26: case 27:
        if (t == E4_S_IFDIR && strcmp(n, "..") && (in2 = find(in, n, len))) {
            if (in2 != in) {
                struct e4_inode *v[2] = {in, in2};
                unsigned nv = 2;

                lock_all(v, &nv);
                e4_unlink(in, n, len, in2);

                while (nv)
                    e4_iunlock(v[--nv]);
            }

            e4_iput(in2);
        }

        break;
    case 28: case 29: { /* renames and links */
        struct e4_inode *nd = pool[b], *src, *victim;

        if (t != E4_S_IFDIR || !nd || type_of(nd) != E4_S_IFDIR || !strcmp(n, ".."))
            break;

        memcpy(tmp, n, len);

        n = name_of(p[4], &len2);

        if (!strcmp(n, ".."))
            break;

        src = find(in, tmp, len);
        victim = find(nd, n, len2);

        if (src && src != in && src != nd && src != victim && victim != in && victim != nd) {
            struct e4_inode *v[4] = {in, nd, src, victim};
            unsigned nv = 4;
            bool dir = type_of(src) == E4_S_IFDIR;

            lock_all(v, &nv);

            if (p[0] % 32 == 28)
                e4_rename(in, tmp, len, src, nd, n, len2, victim, 0);
            else if (!dir)
                e4_link(nd, n, len2, src, victim);

            while (nv)
                e4_iunlock(v[--nv]);
        }

        e4_iput(src);
        e4_iput(victim);

        break;
    }
    case 30: {
        struct e4_setattr sa = {.mask = p[3] | (p[4] & 1) << 8, .mode = 0640, .uid = p[4], .gid = 2, .projid = p[4],
                                .flags = p[4]};

        e4_ilock_excl(in);
        e4_setattr(in, &sa);
        e4_iunlock(in);

        break;
    }
    case 31:
        if (p[3] < 40 && t == E4_S_IFDIR && (in2 = find(in, n, len))) { /* the driver's reparse points */
            struct e4_attr at;

            e4_getattr(in2, &at);

            if (in2 != in && (at.mode & E4_S_IFMT) == E4_S_IFREG && !at.encrypted && !at.size) {
                struct e4_inode *v[2] = {in, in2};
                unsigned nv = 2;

                lock_all(v, &nv);
                e4_make_symlink(in, n, len, in2, "target/of/link", 14);

                while (nv)
                    e4_iunlock(v[--nv]);
            }

            e4_iput(in2);
        } else if (p[3] < 60) {
            if (!e4_reserve_clusters(fs, p[4]))
                e4_unreserve_clusters(fs, p[4]);

            if (p[4] == 7)
                e4_set_label(fs, "label", 5);
        } else if (p[3] < 120) {
            struct e4_attr at;
            int64_t sz2;
            bool xa;

            e4_cached_attr(fs, e4_ino(in), &at, &sz2, &xa);

            if (t == E4_S_IFREG) {
                off &= ~4095ull;

                memset(buf, 1, 4096);
                e4_ilock_shared(in);

                if (!e4_read_needs_core(in))
                    e4_write_inplace(in, off, buf, 4096, 0, &done);

                e4_iunlock(in);
            }
        } else if (a)
            put(a, NULL);

        break;
    }
}

int LLVMFuzzerTestOneInput(const uint8_t *data, size_t size) {
    if (size < 3)
        return 0;

    const struct seed *s = &seeds[data[0] % nseeds];
    unsigned flags = data[1], n = data[2] % 24;
    const uint8_t *p = data + 3, *end = data + size;

    memcpy(image, s->data, s->size);

    for (; n && end - p >= 7; n--, p += 7)
        patch(s, p);

    /* (the features of what's mounted can't all be repaired: the superblock's checksum is) */
    struct e4_super *sb = (struct e4_super *)(image + 1024);
    sb->s_checksum = e4_crc32c(~0u, sb, offsetof(struct e4_super, s_checksum));

    struct e4h_dev dev = {.fd = -1, .wmem = image, .mem = image, .mem_len = s->size, .sector = flags & 1 ? 4096 : 512};
    struct e4_mount_opts mo = {.cache_mb = 2, .nodiscard = flags & 2};
    e4h_fail_seed = flags;
    e4h_fail_alloc = (flags & 0xC0) == 0xC0 ? 64 : 0;
    int err = e4_mount(&dev, s->size, dev.sector, &mo, &fs, NULL, 0);
    e4h_fail_alloc = flags & 0x80 ? (flags & 0x20 ? 16 : 64) : 0;

    if (err) {
        e4h_fail_alloc = 0;

        return 0;
    }

    if (!e4_iget(fs, E4_ROOT_INO, &pool[0]))
        for (n = 0; n < 64 && end - p >= 5; n++, p += 5)
            op(p);

    if (flags & 4)
        e4_shutdown(fs);

    for (unsigned i = 0; i < POOL; i++) {
        e4_iput(pool[i]);

        pool[i] = NULL;
    }

    e4_unmount(fs);

    e4h_fail_alloc = 0;

    return 0;
}
