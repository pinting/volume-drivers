// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Chooses what each epoch writes and trims. This only depends on the seed and the device's
// geometry. Schedule.Replay() in tests/internal/common/pattern does the same calculation and has to
// be kept in sync.

#include "blktest.h"

#define BY_WRITE 1
#define BY_TRIM 2

void create_schedule(schedule* s, const run_options* options) {
    s->writes = allocate_array(options->writes, sizeof(extent));
    s->trims = allocate_array(options->trims + 1, sizeof(extent));
    s->busy = allocate_array(device.sectors, 1);
}

extent choose_extent(rng_t* random, uint32_t max_sectors) {
    extent e = { .count = 1 + (uint32_t)(rng_next(random) % max_sectors) };

    if (e.count > device.sectors)
        e.count = (uint32_t)device.sectors;

    e.start = rng_next(random) % (device.sectors - e.count + 1);

    return e;
}

bool is_busy(const schedule* s, extent sectors) {
    for (uint32_t i = 0; i < sectors.count; i++)
        if (s->busy[sectors.start + i])
            return true;

    return false;
}

// Chooses extents not used by anything else in this epoch. Returns how many it found in the given
// number of tries.
static LONG choose_extents(schedule* s, rng_t* random, LONG tries, uint32_t max_sectors, uint8_t mark, extent* out) {
    LONG count = 0;

    for (LONG i = 0; i < tries; i++) {
        extent e = choose_extent(random, max_sectors);

        if (is_busy(s, e))
            continue;

        memset(s->busy + e.start, mark, e.count);

        out[count++] = e;
    }

    return count;
}

void plan_epoch(schedule* s, uint32_t epoch, const run_options* options) {
    rng_t random;

    rng_init(&random, seed, 1000 + epoch);
    memset(s->busy, 0, device.sectors);

    s->write_count = choose_extents(s, &random, options->writes, options->max_sectors, BY_WRITE, s->writes);
    s->trim_count = choose_extents(s, &random, options->trims, options->max_sectors * 4, BY_TRIM, s->trims);
}
