// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// The contents of the units, and the model of the device, which consists of the generation of each
// unit.

#include "blktest.h"

uint32_t* generations;

void create_model(uint32_t generation) {
    generations = allocate_array(device.units, sizeof(uint32_t));

    for (uint64_t unit = 0; generation && unit < device.units; unit++)
        generations[unit] = generation;
}

void set_generation(const extent* sectors, uint32_t generation) {
    uint64_t first = sectors->start * device.sector_units;
    uint64_t end = (sectors->start + sectors->count) * device.sector_units;

    for (uint64_t unit = first; unit < end; unit++)
        generations[unit] = generation;
}

// This uses splitmix64. The host does the same in tests/internal/common/pattern.
static void fill_unit(uint64_t unit, uint64_t generation, uint64_t* out) {
    uint64_t base = seed * 0x9E3779B97F4A7C15ULL + unit * 0xD1B54A32D192ED03ULL + generation * 0x94D049BB133111EBULL;

    for (unsigned i = 0; i < UNIT / 8; i++) {
        uint64_t x = base + i;

        x ^= x >> 30;
        x *= 0xBF58476D1CE4E5B9ULL;
        x ^= x >> 27;
        x *= 0x94D049BB133111EBULL;
        x ^= x >> 31;
        out[i] = x;
    }
}

void fill_units(uint8_t* data, uint64_t first, uint64_t count, uint64_t generation) {
    for (uint64_t i = 0; i < count; i++)
        fill_unit(first + i, generation, (uint64_t*)(data + i * UNIT));
}

static bool has_generation(const uint8_t* data, uint64_t unit, uint32_t generation) {
    uint64_t expected[UNIT / 8];

    fill_unit(unit, generation, expected);

    return !memcmp(data, expected, UNIT);
}

static void report_unit(const uint8_t* data, uint64_t unit, uint32_t newest, const char* when) {
    for (uint32_t generation = 0; generation <= newest; generation++) {
        if (!has_generation(data, unit, generation))
            continue;

        fail("%s: unit %llu (byte %llu) has generation %u, expected generation %u\n", when, unit, unit * UNIT,
             generation, generations[unit]);

        return;
    }

    fail("%s: unit %llu (byte %llu) has unknown content, expected generation %u\n", when, unit, unit * UNIT,
         generations[unit]);
}

// Compares units with the model, except for those that have been trimmed. If one is wrong, this
// checks whether it matches another generation up to newest.
void check_units(const uint8_t* data, uint64_t first, uint64_t count, uint32_t newest, const char* when) {
    int reported = 0;

    for (uint64_t i = 0; i < count; i++) {
        const uint8_t* unit = data + i * UNIT;

        if (generations[first + i] == TRIMMED || has_generation(unit, first + i, generations[first + i]))
            continue;

        if (reported++ < 4)
            report_unit(unit, first + i, newest, when);
        else
            count_failure();
    }
}

void verify_device(uint32_t newest, const char* when) {
    uint8_t* data = allocate(MIB);
    HANDLE event = create_event(true);
    LONG before = get_failures();

    for (uint64_t offset = 0; offset < device.size; offset += MIB) {
        DWORD size = (DWORD)min(device.size - offset, MIB);

        if (do_io(false, offset, data, size, event))
            check_units(data, offset / UNIT, size / UNIT, newest, when);
    }

    report("VERIFY %s: %s\n", when, get_failures() == before ? "ok" : "MISMATCH");

    VirtualFree(data, 0, MEM_RELEASE);
    CloseHandle(event);
}
