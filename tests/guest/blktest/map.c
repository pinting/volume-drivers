// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Files containing the generation of each unit, as run-length encoded lines "start count
// generation".

#include "blktest.h"

void write_map(const wchar_t* path) {
    FILE* file = _wfopen(path, L"wb");
    uint64_t start = 0;

    if (!file)
        die("open map");

    for (uint64_t unit = 1; unit <= device.units; unit++) {
        if (unit < device.units && generations[unit] == generations[start])
            continue;

        fprintf(file, "%llu %llu %u\n", start, unit - start, generations[start]);

        start = unit;
    }

    if (fflush(file) || fclose(file))
        die("write map");
}

void read_map(const wchar_t* path) {
    FILE* file = _wfopen(path, L"rb");
    unsigned long long start, count;
    uint64_t total = 0;
    unsigned generation;

    if (!file)
        die("open map");

    while (fscanf(file, "%llu %llu %u", &start, &count, &generation) == 3) {
        if (start != total || start + count > device.units) {
            printf("FATAL bad map line %llu %llu %u\n", start, count, generation);
            ExitProcess(2);
        }

        for (uint64_t unit = start; unit < start + count; unit++)
            generations[unit] = generation;

        total += count;
    }

    fclose(file);

    if (total != device.units) {
        printf("FATAL map covers %llu of %llu units\n", total, device.units);
        ExitProcess(2);
    }
}

uint32_t find_newest(void) {
    uint32_t newest = 0;

    for (uint64_t unit = 0; unit < device.units; unit++)
        if (generations[unit] != TRIMMED && generations[unit] > newest)
            newest = generations[unit];

    return newest;
}
