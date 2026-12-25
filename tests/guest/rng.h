// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// The generator (xorshift64*) of what blktest and fsx write. The host recomputes that: it must stay as Rng in
// tests/internal/common/pattern is.

#pragma once

#include <stdint.h>

typedef struct {
    uint64_t x;
} rng_t;

static inline void rng_init(rng_t* r, uint64_t seed, uint64_t stream) {
    r->x = seed * 0x9E3779B97F4A7C15ULL + (stream + 1) * 0xD1B54A32D192ED03ULL;

    if (r->x == 0)
        r->x = 1;
}

static inline uint64_t rng_next(rng_t* r) {
    r->x ^= r->x >> 12;
    r->x ^= r->x << 25;
    r->x ^= r->x >> 27;

    return r->x * 0x2545F4914F6CDD1DULL;
}
