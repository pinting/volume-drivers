// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Implements I/O, memory allocation, time and messages for the core. E4_FAIL_READ_AFTER=n makes all
// reads fail after the first n.

#define _GNU_SOURCE
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

#include "e4.h"
#include "os_host.h"

#define DISCARD_CHUNK (1 << 20)
#define POISON 0xD5

int e4h_log_level = 1;
bool e4h_no_sleep;
long e4h_corruptions;
unsigned e4h_fail_alloc;
uint32_t e4h_fail_seed;

#ifdef __SANITIZE_ADDRESS__
void __sanitizer_print_stack_trace(void);

// Prints where each simulated failure has happened.
static void trace_failure(void) {
    if (!getenv("E4_NOMEM_TRACE"))
        return;

    fprintf(stderr, "NOMEM\n");
    __sanitizer_print_stack_trace();
}
#else
static void trace_failure(void) {
}
#endif

static bool is_out_of_memory(void) {
    if (!e4h_fail_alloc)
        return false;

    e4h_fail_seed = e4h_fail_seed * 1664525u + 1013904223u;

    if ((e4h_fail_seed >> 16) % e4h_fail_alloc)
        return false;

    trace_failure();

    return true;
}

void* e4_os_alloc(size_t size) {
    return is_out_of_memory() ? NULL : malloc(size ? size : 1);
}

void* e4_os_zalloc(size_t size) {
    return is_out_of_memory() ? NULL : calloc(1, size ? size : 1);
}

void e4_os_free(void* p) {
    free(p);
}

static void check_request(const struct e4h_dev* device, const char* what, uint64_t offset, size_t size) {
    if (offset % device->sector == 0 && size % device->sector == 0)
        return;

    fprintf(stderr, "unaligned %s %llu+%zu\n", what, (unsigned long long)offset, size);
    abort();
}

static bool is_beyond(const struct e4h_dev* device, uint64_t offset, size_t size) {
    return offset > device->mem_len || size > device->mem_len - offset;
}

static bool is_read_failing(void) {
    static long left = -1;

    if (left == -1) {
        const char* after = getenv("E4_FAIL_READ_AFTER");

        left = after ? atol(after) : -2;
    }

    return left >= 0 && left-- == 0;
}

static void read_memory(const struct e4h_dev* device, uint64_t offset, uint8_t* data, size_t size) {
    size_t there = 0;

    if (offset < device->mem_len)
        there = device->mem_len - offset < size ? device->mem_len - offset : size;

    if (there)
        memcpy(data, device->mem + offset, there);

    memset(data + there, 0, size - there);
}

// beyond the end of the image we return zeroes, like for a sparse file
static int read_image(const struct e4h_dev* device, uint64_t offset, uint8_t* data, size_t size) {
    size_t done = 0;

    while (done < size) {
        ssize_t count = pread(device->fd, data + done, size - done, (off_t)(offset + done));

        if (count < 0)
            return E4_ERR_IO;

        if (count == 0)
            break;

        done += count;
    }

    memset(data + done, 0, size - done);
    e4h_cache_read(offset, data, size);

    return 0;
}

int e4_os_read(void* dev, uint64_t offset, void* data, size_t size) {
    struct e4h_dev* device = dev;

    check_request(device, "read", offset, size);

    if (is_read_failing())
        return E4_ERR_IO;

    if (device->wmem) {
        if (is_beyond(device, offset, size))
            return E4_ERR_IO;

        memcpy(data, device->wmem + offset, size);

        return 0;
    }

    __atomic_add_fetch(&device->reads, 1, __ATOMIC_RELAXED);

    if (device->mem) {
        read_memory(device, offset, data, size);

        return 0;
    }

    return read_image(device, offset, data, size);
}

int e4_os_write(void* dev, uint64_t offset, const void* data, size_t size, unsigned flags) {
    struct e4h_dev* device = dev;

    check_request(device, "write", offset, size);

    if (device->readonly) {
        fprintf(stderr, "write to a read-only device at %llu\n", (unsigned long long)offset);
        abort();
    }

    if (device->wmem) {
        if (is_beyond(device, offset, size))
            return E4_ERR_IO;

        memcpy(device->wmem + offset, data, size);

        return 0;
    }

    __atomic_add_fetch(&device->writes, 1, __ATOMIC_RELAXED);

    return e4h_cache_write(device, offset, data, size, flags & E4_IO_DURABLE);
}

// A TRIM writes a poison pattern through the simulated disk, including its volatile cache and power
// cuts. If a cluster is discarded while still in use, this shows up as damage when comparing trees
// or running e2fsck. E4_HOST_DISCARD=0 simulates a device without TRIM.
int e4_os_discard(void* dev, const uint64_t* ranges, unsigned count) {
    const char* setting = getenv("E4_HOST_DISCARD");
    uint8_t* poison;
    int err = 0;

    if (setting && !strcmp(setting, "0"))
        return E4_ERR_UNSUPP;

    poison = malloc(DISCARD_CHUNK);

    if (!poison)
        abort();

    memset(poison, POISON, DISCARD_CHUNK);

    for (unsigned i = 0; i < count && !err; i++) {
        uint64_t offset = ranges[2 * i];
        uint64_t end = offset + ranges[2 * i + 1];

        while (offset < end && !err) {
            size_t size = end - offset < DISCARD_CHUNK ? end - offset : DISCARD_CHUNK;

            err = e4_os_write(dev, offset, poison, size, 0);

            offset += size;
        }
    }

    free(poison);

    return err;
}

int e4_os_flush(void* dev) {
    struct e4h_dev* device = dev;

    if (device->wmem)
        return 0;

    if (e4h_cache_flush(device))
        return E4_ERR_IO;

    return fdatasync(device->fd) ? E4_ERR_IO : 0;
}

void* e4_os_self(void) {
    static __thread char self;

    return &self;
}

void e4_os_now(int64_t* seconds, uint32_t* nanoseconds) {
    struct timespec now;

    clock_gettime(CLOCK_REALTIME, &now);

    *seconds = now.tv_sec;
    *nanoseconds = (uint32_t)now.tv_nsec;
}

uint64_t e4_os_ticks_ms(void) {
    struct timespec now;

    clock_gettime(CLOCK_MONOTONIC, &now);

    return (uint64_t)now.tv_sec * 1000 + now.tv_nsec / 1000000;
}

void e4_os_sleep_ms(uint32_t ms) {
    struct timespec time = { .tv_sec = ms / 1000, .tv_nsec = (long)(ms % 1000) * 1000000 };

    if (!e4h_no_sleep)
        nanosleep(&time, NULL);
}

void e4_os_log(int level, const char* format, ...) {
    va_list arguments;

    if (level > e4h_log_level)
        return;

    va_start(arguments, format);
    fprintf(stderr, "[%c] ", "EWID"[level & 3]);
    vfprintf(stderr, format, arguments);
    fputc('\n', stderr);
    va_end(arguments);
}

void e4_os_corrupt(void* dev, const char* what, uint64_t where) {
    __atomic_add_fetch(&e4h_corruptions, 1, __ATOMIC_RELAXED);
}
