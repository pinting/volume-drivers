// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi
#ifndef OS_HOST_H
#define OS_HOST_H

#include <stdbool.h>
#include <stdint.h>

struct e4h_dev {
    int fd;
    const uint8_t *mem;     /* an in-memory device instead of fd (fuzzing) */
    uint64_t mem_len;
    uint8_t *wmem;          /* the same, writable, the whole device */
    uint32_t sector;
    bool readonly;
    uint64_t reads, writes;
};

struct e4_fs;
int e4h_stress(struct e4_fs *fs, unsigned threads, unsigned seconds, unsigned seed, bool shutdown);

extern int e4h_log_level;
extern bool e4h_no_sleep;
extern long e4h_corruptions;

#endif
