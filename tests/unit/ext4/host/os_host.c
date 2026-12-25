// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi
//
// The ext4 core's OS interface for host tests: POSIX file I/O on an image, pthread
// locks. Optional fault injection: E4_FAIL_READ_AFTER=n fails reads after n of them;
// E4_CRASH_AFTER_WRITES=n cuts the power during the write after n (exit code 99):
// until then the device acts like a disk with a volatile write cache - writes stay
// pending until a flush, FUA writes are durable at once - and at the cut a random
// subset of the pending writes (E4_CRASH_SEED) reaches the image, and of the one under way,
// whole or only some of their sectors. E4_REPORT_WRITES prints the number of writes at exit.

#define _GNU_SOURCE
#include <pthread.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

#include "e4.h"
#include "os_host.h"

int e4h_log_level = 1;
bool e4h_no_sleep;
long e4h_corruptions;
static long reads_left = -1;
static long writes_left = -1;
static long writes_done;

/* the simulated write cache */
struct pending {
    uint64_t off;
    size_t len;
    uint8_t *data;
};
static struct pending *cache;
static size_t cache_n, cache_cap;

static int raw_write(int fd, uint64_t off, const void *buf, size_t len) {
    while (len) {
        ssize_t n = pwrite(fd, buf, len, (off_t)off);

        if (n <= 0)
            return E4_ERR_IO;

        buf = (const char *)buf + n;
        off += n;
        len -= n;
    }

    return 0;
}

/* overlays the pending writes (oldest first) on what a read got from the image */
static void cache_overlay(uint64_t off, void *buf, size_t len) {
    for (size_t i = 0; i < cache_n; i++) {
        struct pending *p = &cache[i];
        uint64_t s = p->off > off ? p->off : off;
        uint64_t e = p->off + p->len < off + len ? p->off + p->len : off + len;

        if (s < e)
            memcpy((uint8_t *)buf + (s - off), p->data + (s - p->off), e - s);
    }
}

static int cache_flush(int fd) {
    for (size_t i = 0; i < cache_n; i++) {
        if (raw_write(fd, cache[i].off, cache[i].data, cache[i].len))
            return E4_ERR_IO;

        free(cache[i].data);
    }

    cache_n = 0;

    return 0;
}

static void report_writes(void) {
    fprintf(stderr, "writes %ld\n", writes_done);
}

/* what a cut leaves of a write: all of it, nothing, or some of its sectors */
static void torn_write(int fd, uint64_t off, const uint8_t *data, size_t len, uint32_t sector, unsigned *seed) {
    unsigned how = (*seed = *seed * 1103515245u + 12345u) >> 16 & 3;

    if (how == 0)
        return;

    if (how == 1) {
        raw_write(fd, off, data, len);

        return;
    }

    for (size_t i = 0; i < len; i += sector) {
        *seed = *seed * 1103515245u + 12345u;

        if (*seed >> 16 & 1)
            raw_write(fd, off + i, data + i, sector);
    }
}

static void power_cut(struct e4h_dev *d, uint64_t off, const void *buf, size_t len) {
    const char *e = getenv("E4_CRASH_SEED");
    unsigned seed = e ? (unsigned)atol(e) : 1;

    for (size_t i = 0; i < cache_n; i++)
        torn_write(d->fd, cache[i].off, cache[i].data, cache[i].len, d->sector, &seed);

    torn_write(d->fd, off, buf, len, d->sector, &seed);

    if (getenv("E4_REPORT_WRITES"))
        report_writes();

    _exit(99);
}

/* (fuzzing: one thread) */
#if defined(__SANITIZE_ADDRESS__)
void __sanitizer_print_stack_trace(void);
#endif
unsigned e4h_fail_alloc;
uint32_t e4h_fail_seed;
static bool no_memory(void) {
    if (!e4h_fail_alloc)
        return false;

    e4h_fail_seed = e4h_fail_seed * 1664525u + 1013904223u;

    if ((e4h_fail_seed >> 16) % e4h_fail_alloc)
        return false;
#if defined(__SANITIZE_ADDRESS__)
    if (getenv("E4_NOMEM_TRACE")) { /* where each injected failure hits (the ASan build's stacks) */
        fprintf(stderr, "NOMEM\n");
        __sanitizer_print_stack_trace();
    }
#endif
    return true;
}

void *e4_os_alloc(size_t size) {
    return no_memory() ? NULL : malloc(size ? size : 1);
}

void *e4_os_zalloc(size_t size) {
    return no_memory() ? NULL : calloc(1, size ? size : 1);
}

void e4_os_free(void *p) {
    free(p);
}

/* A reader/writer lock that knows its exclusive owner, so a recursive acquisition (which
 * a pthread rwlock answers with EDEADLK, after which the unlocks corrupt it) stops the
 * program with a message instead of hanging it later. */
struct e4_lock {
    pthread_mutex_t m;
    pthread_cond_t cv;
    pthread_t owner;            /* the exclusive owner while excl > 0 */
    unsigned excl;              /* 1 while held exclusively */
    unsigned shared;            /* shared holders */
};

e4_lock *e4_os_lock_new(void) {
    e4_lock *l = calloc(1, sizeof(*l));

    if (l) {
        pthread_mutex_init(&l->m, NULL);
        pthread_cond_init(&l->cv, NULL);
    }

    return l;
}

void e4_os_lock_free(e4_lock *l) {
    if (l->excl || l->shared) {
        fprintf(stderr, "e4walk: freeing a held lock (%u exclusive, %u shared)\n", l->excl, l->shared);
        abort();
    }

    pthread_cond_destroy(&l->cv);
    pthread_mutex_destroy(&l->m);
    free(l);
}

static bool mine(e4_lock *l) {
    return l->excl && pthread_equal(l->owner, pthread_self());
}

/* the core's locks aren't recursive (e4_os.h): taking one again would deadlock with a
 * plain rwlock, or corrupt it; say so at once */
static void recursion(const char *what) {
    fprintf(stderr, "e4walk: a lock this thread holds exclusively taken again (%s)\n", what);
    abort();
}

static bool lock_shared(e4_lock *l, bool wait) {
    pthread_mutex_lock(&l->m);

    if (mine(l))
        recursion("shared");

    while (l->excl && wait)
        pthread_cond_wait(&l->cv, &l->m);

    bool ok = !l->excl;

    if (ok)
        l->shared++;

    pthread_mutex_unlock(&l->m);

    return ok;
}

static bool lock_excl(e4_lock *l, bool wait) {
    pthread_mutex_lock(&l->m);

    if (mine(l))
        recursion("exclusive");

    while ((l->excl || l->shared) && wait)
        pthread_cond_wait(&l->cv, &l->m);

    bool ok = !l->excl && !l->shared;

    if (ok) {
        l->owner = pthread_self();
        l->excl = 1;
    }

    pthread_mutex_unlock(&l->m);

    return ok;
}

void e4_os_lock_shared(e4_lock *l) {
    lock_shared(l, true);
}

void e4_os_lock_excl(e4_lock *l) {
    lock_excl(l, true);
}

bool e4_os_try_shared(e4_lock *l) {
    return lock_shared(l, false);
}

bool e4_os_try_excl(e4_lock *l) {
    return lock_excl(l, false);
}

void e4_os_unlock(e4_lock *l) {
    pthread_mutex_lock(&l->m);

    if (mine(l))
        l->excl--;
    else if (l->shared)
        l->shared--;
    else {
        fprintf(stderr, "e4walk: releasing a lock that isn't held\n");
        abort();
    }

    if (!l->excl && !l->shared)
        pthread_cond_broadcast(&l->cv);

    pthread_mutex_unlock(&l->m);
}

/* an error-checking mutex: a recursive lock or a foreign unlock stops the program */
struct e4_mutex {
    pthread_mutex_t m;
};
e4_mutex *e4_os_mutex_new(void) {
    e4_mutex *m = malloc(sizeof(*m));
    pthread_mutexattr_t a;

    if (!m)
        return NULL;

    pthread_mutexattr_init(&a);
    pthread_mutexattr_settype(&a, PTHREAD_MUTEX_ERRORCHECK);
    pthread_mutex_init(&m->m, &a);
    pthread_mutexattr_destroy(&a);

    return m;
}

void e4_os_mutex_free(e4_mutex *m) {
    if (pthread_mutex_destroy(&m->m)) {
        fprintf(stderr, "e4walk: freeing a held mutex\n");
        abort();
    }

    free(m);
}

void e4_os_mutex_lock(e4_mutex *m) {
    if (pthread_mutex_lock(&m->m)) {
        fprintf(stderr, "e4walk: a mutex taken again by its holder\n");
        abort();
    }
}

void e4_os_mutex_unlock(e4_mutex *m) {
    if (pthread_mutex_unlock(&m->m)) {
        fprintf(stderr, "e4walk: releasing a mutex that isn't held\n");
        abort();
    }
}

int e4_os_read(void *dev, uint64_t off, void *buf, size_t len) {
    struct e4h_dev *d = dev;

    if (off % d->sector || len % d->sector) {
        fprintf(stderr, "unaligned read %llu+%zu\n", (unsigned long long)off, len);
        abort();
    }

    if (reads_left == -1) {
        const char *e = getenv("E4_FAIL_READ_AFTER");
        reads_left = e ? atol(e) : -2;
    }

    if (reads_left >= 0 && reads_left-- == 0)
        return E4_ERR_IO;

    if (d->wmem) {
        if (off > d->mem_len || len > d->mem_len - off)
            return E4_ERR_IO;

        memcpy(buf, d->wmem + off, len);

        return 0;
    }

    if (d->mem) {
        /* the input, then zeros */
        if (off < d->mem_len) {
            size_t n = (size_t)(d->mem_len - off < len ? d->mem_len - off : len);

            memcpy(buf, d->mem + off, n);
            memset((char *)buf + n, 0, len - n);
        } else
            memset(buf, 0, len);

        __atomic_add_fetch(&d->reads, 1, __ATOMIC_RELAXED);

        return 0;
    }

    void *buf0 = buf;
    uint64_t off0 = off;
    size_t len0 = len;

    while (len) {
        ssize_t n = pread(d->fd, buf, len, (off_t)off);

        if (n < 0)
            return E4_ERR_IO;

        if (n == 0) {
            memset(buf, 0, len); /* beyond the image: zeros, like a sparse file */

            break;
        }

        buf = (char *)buf + n;
        off += n;
        len -= n;
    }

    if (cache_n)
        cache_overlay(off0, buf0, len0);

    __atomic_add_fetch(&d->reads, 1, __ATOMIC_RELAXED);

    return 0;
}

int e4_os_write(void *dev, uint64_t off, const void *buf, size_t len, unsigned flags) {
    struct e4h_dev *d = dev;

    (void)flags;

    if (off % d->sector || len % d->sector) {
        fprintf(stderr, "unaligned write %llu+%zu\n", (unsigned long long)off, len);
        abort();
    }

    if (d->readonly) {
        fprintf(stderr, "write to a read-only device at %llu\n", (unsigned long long)off);
        abort();
    }

    if (d->wmem) {
        if (off > d->mem_len || len > d->mem_len - off)
            return E4_ERR_IO;

        memcpy(d->wmem + off, buf, len);

        return 0;
    }

    if (writes_left == -1) {
        const char *e = getenv("E4_CRASH_AFTER_WRITES");
        writes_left = e ? atol(e) : -2;

        if (getenv("E4_REPORT_WRITES"))
            atexit(report_writes);
    }

    if (writes_left >= 0 && writes_left-- == 0)
        power_cut(d, off, buf, len); /* everything after this write never happens */

    __atomic_add_fetch(&writes_done, 1, __ATOMIC_RELAXED);
    __atomic_add_fetch(&d->writes, 1, __ATOMIC_RELAXED);

    if (writes_left < 0)
        return raw_write(d->fd, off, buf, len);

    if (flags & E4_IO_FUA) {
        /* durable now; older pending writes of the same sectors carry the new data */
        for (size_t i = 0; i < cache_n; i++) {
            struct pending *p = &cache[i];
            uint64_t s = p->off > off ? p->off : off;
            uint64_t e = p->off + p->len < off + len ? p->off + p->len : off + len;

            if (s < e)
                memcpy(p->data + (s - p->off), (const uint8_t *)buf + (s - off), e - s);
        }

        return raw_write(d->fd, off, buf, len);
    }

    if (cache_n == cache_cap) {
        cache_cap = cache_cap ? cache_cap * 2 : 256;
        cache = realloc(cache, cache_cap * sizeof(*cache));

        if (!cache)
            abort();
    }

    uint8_t *copy = malloc(len);

    if (!copy)
        abort();

    memcpy(copy, buf, len);

    cache[cache_n++] = (struct pending){off, len, copy};

    return 0;
}

/* A TRIM writes a poison pattern through the simulated disk (with its volatile cache and
 * power cuts): a cluster discarded while still in use then shows up as damage in the
 * comparisons and e2fsck runs of the tests. E4_HOST_DISCARD=0: a device without TRIM. */
int e4_os_discard(void *dev, const uint64_t *r, unsigned n) {
    static uint8_t *poison;
    const size_t chunk = 1 << 20;
    const char *e = getenv("E4_HOST_DISCARD");

    if (e && !strcmp(e, "0"))
        return E4_ERR_UNSUPP;

    if (!poison) {
        poison = malloc(chunk);

        if (!poison)
            abort();

        memset(poison, 0xD5, chunk);
    }

    for (unsigned i = 0; i < n; i++)
        for (uint64_t off = r[2 * i], left = r[2 * i + 1]; left;) {
            size_t len = left < chunk ? (size_t)left : chunk;
            int err = e4_os_write(dev, off, poison, len, 0);

            if (err)
                return err;

            off += len;
            left -= len;
        }

    return 0;
}

int e4_os_flush(void *dev) {
    struct e4h_dev *d = dev;

    if (d->wmem)
        return 0;

    if (cache_n && cache_flush(d->fd))
        return E4_ERR_IO;

    return fdatasync(d->fd) ? E4_ERR_IO : 0;
}

void *e4_os_self(void) {
    static __thread char self;

    return &self;
}

void e4_os_now(int64_t *sec, uint32_t *nsec) {
    struct timespec ts;

    clock_gettime(CLOCK_REALTIME, &ts);

    *sec = ts.tv_sec;
    *nsec = (uint32_t)ts.tv_nsec;
}

uint64_t e4_os_ticks_ms(void) {
    struct timespec ts;

    clock_gettime(CLOCK_MONOTONIC, &ts);

    return (uint64_t)ts.tv_sec * 1000 + ts.tv_nsec / 1000000;
}

void e4_os_sleep_ms(uint32_t ms) {
    if (e4h_no_sleep)
        return;

    struct timespec ts = {ms / 1000, (long)(ms % 1000) * 1000000};

    nanosleep(&ts, NULL);
}

void e4_os_log(int level, const char *fmt, ...) {
    va_list ap;

    if (level > e4h_log_level)
        return;

    va_start(ap, fmt);
    fprintf(stderr, "[%c] ", "EWID"[level & 3]);
    vfprintf(stderr, fmt, ap);
    fputc('\n', stderr);
    va_end(ap);
}

void e4_os_corrupt(void *dev, const char *what, uint64_t where) {
    (void)dev;
    (void)what;
    (void)where;
    __atomic_add_fetch(&e4h_corruptions, 1, __ATOMIC_RELAXED);
}
