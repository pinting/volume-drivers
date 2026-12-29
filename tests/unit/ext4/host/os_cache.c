// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Simulates a disk with a volatile write cache that loses power. E4_CRASH_AFTER_WRITES=n does this
// during the write after the first n (with exit code 99). Until then writes stay in the cache until
// there's a flush, and durable ones go to the disk immediately. When the power is cut, a random
// subset of the cache (depending on E4_CRASH_SEED) and of the current write reaches the image. For
// each of these it's either all of it or only some of the sectors. E4_REPORT_WRITES prints the
// number of writes when exiting.

#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include "e4.h"
#include "os_host.h"

#define CUT_CODE 99

typedef struct {
    uint64_t offset;
    size_t size;
    uint8_t* data;
} cached_write;

static cached_write* cache; // oldest first
static size_t cache_count;
static size_t cache_capacity;
static long writes_done;

static int write_image(int fd, uint64_t offset, const void* data, size_t size) {
    const uint8_t* bytes = data;

    while (size) {
        ssize_t done = pwrite(fd, bytes, size, (off_t)offset);

        if (done <= 0)
            return E4_ERR_IO;

        bytes += done;
        offset += done;
        size -= done;
    }

    return 0;
}

static void report_writes(void) {
    fprintf(stderr, "writes %ld\n", writes_done);
}

// Returns the number of writes before the power gets cut, or -1 if this isn't going to happen.
static long get_cut(void) {
    static long cut = -2;

    if (cut == -2) {
        const char* after = getenv("E4_CRASH_AFTER_WRITES");

        cut = after ? atol(after) : -1;

        if (getenv("E4_REPORT_WRITES"))
            atexit(report_writes);
    }

    return cut;
}

static unsigned get_random(unsigned* seed) {
    *seed = *seed * 1103515245u + 12345u;

    return *seed >> 16;
}

// Writes what a power cut leaves of a write, which is all of it, nothing, or some of its sectors.
static void tear(const struct e4h_dev* device, uint64_t offset, const uint8_t* data, size_t size, unsigned* seed) {
    unsigned how = get_random(seed) & 3;

    if (how == 0)
        return;

    if (how == 1) {
        write_image(device->fd, offset, data, size);

        return;
    }

    for (size_t i = 0; i < size; i += device->sector)
        if (get_random(seed) & 1)
            write_image(device->fd, offset + i, data + i, device->sector);
}

static void cut_power(const struct e4h_dev* device, uint64_t offset, const void* data, size_t size) {
    const char* number = getenv("E4_CRASH_SEED");
    unsigned seed = number ? (unsigned)atol(number) : 1;

    for (size_t i = 0; i < cache_count; i++)
        tear(device, cache[i].offset, cache[i].data, cache[i].size, &seed);

    tear(device, offset, data, size, &seed);

    if (getenv("E4_REPORT_WRITES"))
        report_writes();

    _exit(CUT_CODE);
}

// Finds the overlap between a cached write and a range.
static bool find_overlap(const cached_write* w, uint64_t offset, size_t size, uint64_t* start, size_t* length) {
    uint64_t end = w->offset + w->size < offset + size ? w->offset + w->size : offset + size;

    *start = w->offset > offset ? w->offset : offset;

    if (*start >= end)
        return false;

    *length = end - *start;

    return true;
}

void e4h_cache_read(uint64_t offset, void* data, size_t size) {
    for (size_t i = 0; i < cache_count; i++) {
        uint64_t start;
        size_t length;

        if (find_overlap(&cache[i], offset, size, &start, &length))
            memcpy((uint8_t*)data + (start - offset), cache[i].data + (start - cache[i].offset), length);
    }
}

// Updates older cached writes to the same sectors, as these mustn't restore the previous contents.
static void update_cache(uint64_t offset, const void* data, size_t size) {
    for (size_t i = 0; i < cache_count; i++) {
        uint64_t start;
        size_t length;

        if (find_overlap(&cache[i], offset, size, &start, &length))
            memcpy(cache[i].data + (start - cache[i].offset), (const uint8_t*)data + (start - offset), length);
    }
}

static void add_to_cache(uint64_t offset, const void* data, size_t size) {
    uint8_t* copy = malloc(size);

    if (cache_count == cache_capacity) {
        cache_capacity = cache_capacity ? cache_capacity * 2 : 256;
        cache = realloc(cache, cache_capacity * sizeof(*cache));
    }

    if (!copy || !cache)
        abort();

    memcpy(copy, data, size);

    cache[cache_count++] = (cached_write){ .offset = offset, .size = size, .data = copy };
}

int e4h_cache_write(struct e4h_dev* device, uint64_t offset, const void* data, size_t size, bool durable) {
    long cut = get_cut();

    if (cut >= 0 && writes_done == cut)
        cut_power(device, offset, data, size);

    __atomic_add_fetch(&writes_done, 1, __ATOMIC_RELAXED);

    if (cut >= 0 && !durable) {
        add_to_cache(offset, data, size);

        return 0;
    }

    update_cache(offset, data, size);

    return write_image(device->fd, offset, data, size);
}

int e4h_cache_flush(struct e4h_dev* device) {
    // without a power cut the cache isn't used, and there can be several threads flushing at the
    // same time
    if (get_cut() < 0)
        return 0;

    for (size_t i = 0; i < cache_count; i++) {
        if (write_image(device->fd, cache[i].offset, cache[i].data, cache[i].size))
            return E4_ERR_IO;

        free(cache[i].data);
    }

    cache_count = 0;

    return 0;
}
