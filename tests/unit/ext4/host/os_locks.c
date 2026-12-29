// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Locks for the core. These aren't recursive, see e4_os.h. If a thread acquires a lock that it
// already holds, or releases one that it doesn't hold, the program prints a message and exits
// immediately.

#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>

#include "e4.h"
#include "os_host.h"

// pthread's rwlock returns EDEADLK for a recursive acquisition, and the unlocks after this would
// corrupt it
struct e4_lock {
    pthread_mutex_t mutex;
    pthread_cond_t changed;
    pthread_t owner; // only valid while it's held exclusively
    bool exclusive;
    unsigned shared; // number of shared holders
};

struct e4_mutex {
    pthread_mutex_t mutex;
};

static void stop(const char* what) {
    fprintf(stderr, "e4walk: %s\n", what);
    abort();
}

e4_lock* e4_os_lock_new(void) {
    e4_lock* lock = calloc(1, sizeof(*lock));

    if (!lock)
        return NULL;

    pthread_mutex_init(&lock->mutex, NULL);
    pthread_cond_init(&lock->changed, NULL);

    return lock;
}

void e4_os_lock_free(e4_lock* lock) {
    if (lock->exclusive || lock->shared)
        stop("freeing a lock that is held");

    pthread_cond_destroy(&lock->changed);
    pthread_mutex_destroy(&lock->mutex);
    free(lock);
}

static bool is_mine(const e4_lock* lock) {
    return lock->exclusive && pthread_equal(lock->owner, pthread_self());
}

static bool lock_shared(e4_lock* lock, bool wait) {
    bool ok;

    pthread_mutex_lock(&lock->mutex);

    if (is_mine(lock))
        stop("a lock that this thread holds exclusively taken again (shared)");

    while (lock->exclusive && wait)
        pthread_cond_wait(&lock->changed, &lock->mutex);

    ok = !lock->exclusive;

    if (ok)
        lock->shared++;

    pthread_mutex_unlock(&lock->mutex);

    return ok;
}

static bool lock_exclusively(e4_lock* lock, bool wait) {
    bool ok;

    pthread_mutex_lock(&lock->mutex);

    if (is_mine(lock))
        stop("a lock that this thread holds exclusively taken again (exclusively)");

    while ((lock->exclusive || lock->shared) && wait)
        pthread_cond_wait(&lock->changed, &lock->mutex);

    ok = !lock->exclusive && !lock->shared;

    if (ok) {
        lock->owner = pthread_self();
        lock->exclusive = true;
    }

    pthread_mutex_unlock(&lock->mutex);

    return ok;
}

void e4_os_lock_shared(e4_lock* lock) {
    lock_shared(lock, true);
}

void e4_os_lock_excl(e4_lock* lock) {
    lock_exclusively(lock, true);
}

bool e4_os_try_shared(e4_lock* lock) {
    return lock_shared(lock, false);
}

bool e4_os_try_excl(e4_lock* lock) {
    return lock_exclusively(lock, false);
}

void e4_os_unlock(e4_lock* lock) {
    pthread_mutex_lock(&lock->mutex);

    if (is_mine(lock))
        lock->exclusive = false;
    else if (lock->shared)
        lock->shared--;
    else
        stop("releasing a lock that isn't held");

    if (!lock->shared)
        pthread_cond_broadcast(&lock->changed);

    pthread_mutex_unlock(&lock->mutex);
}

e4_mutex* e4_os_mutex_new(void) {
    e4_mutex* mutex = malloc(sizeof(*mutex));
    pthread_mutexattr_t attributes;

    if (!mutex)
        return NULL;

    pthread_mutexattr_init(&attributes);
    pthread_mutexattr_settype(&attributes, PTHREAD_MUTEX_ERRORCHECK);
    pthread_mutex_init(&mutex->mutex, &attributes);
    pthread_mutexattr_destroy(&attributes);

    return mutex;
}

void e4_os_mutex_free(e4_mutex* mutex) {
    if (pthread_mutex_destroy(&mutex->mutex))
        stop("freeing a mutex that is held");

    free(mutex);
}

void e4_os_mutex_lock(e4_mutex* mutex) {
    if (pthread_mutex_lock(&mutex->mutex))
        stop("a mutex taken again by its holder");
}

void e4_os_mutex_unlock(e4_mutex* mutex) {
    if (pthread_mutex_unlock(&mutex->mutex))
        stop("releasing a mutex that isn't held");
}
