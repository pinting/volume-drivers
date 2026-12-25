// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// The ext4 core's OS interface (e4_os.h) for programs on the host.

#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

// The device: an image file, or memory (for the fuzzers).
struct e4h_dev {
    int fd;
    const uint8_t* mem; // read-only, instead of fd; behind it come zeros
    uint8_t* wmem; // the same, writable, the whole device
    uint64_t mem_len;
    uint32_t sector;
    bool readonly;
    uint64_t reads;
    uint64_t writes;
};

extern int e4h_log_level;
extern bool e4h_no_sleep;
extern long e4h_corruptions; // reported by the core
extern unsigned e4h_fail_alloc; // one in this many allocations fails (0: none)
extern uint32_t e4h_fail_seed;

// os_cache.c: the volatile cache of a disk that may lose its power
int e4h_cache_write(struct e4h_dev* device, uint64_t offset, const void* data, size_t size, bool durable);
void e4h_cache_read(uint64_t offset, void* data, size_t size); // puts what is only in the cache over what was read
int e4h_cache_flush(struct e4h_dev* device);
