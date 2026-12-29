// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests luks_foreign_signature. It has to recognize real images created by mkfs, sgdisk, sfdisk and
// cryptsetup, but not a copy of the container's own header, or random data (ciphertext).
//   luks_foreign_test SECTOR UUID|- found|clean IMAGE...
//   luks_foreign_test random

#include <stdlib.h>

#include "check.h"
#include "luks_foreign.h"

#define STARTS 1000000

static uint8_t start[LUKS_FOREIGN_PROBE_BYTES]; // start of the device

static uint64_t get_random(void) {
    static uint64_t state = 0x9e3779b97f4a7c15ull;

    state ^= state << 13;
    state ^= state >> 7;
    state ^= state << 17;

    return state;
}

static void fill_range(size_t from, size_t to) {
    for (; from < to; from += 8) {
        uint64_t number = get_random();

        memcpy(start + from, &number, sizeof(number));
    }
}

static void check_random(void) {
    static const uint8_t uuid[16];

    for (int i = 0; i < STARTS; i++) {
        const char* found;

        // the only parts that get searched for signatures
        fill_range(0, 8192);
        fill_range(65536, sizeof(start));

        found = luks_foreign_signature(start, sizeof(start), i & 1 ? 4096 : 512, 1ull << 34, uuid);

        CHECK(!found, "random start %d taken for %s", i, found);
    }
}

static void check_image(const char* path, unsigned sector_size, const uint8_t* uuid, bool expected) {
    FILE* file = fopen(path, "rb");
    const char* found;
    size_t size;

    if (!file) {
        perror(path);
        exit(2);
    }

    size = fread(start, 1, sizeof(start), file);

    fseeko(file, 0, SEEK_END);

    found = luks_foreign_signature(start, size, sector_size, (uint64_t)ftello(file), uuid);

    fclose(file);
    printf("%s: %s\n", path, found ? found : "nothing found");
    CHECK(!!found == expected, "%s: %s", path, found ? "refused" : "not refused");
}

int main(int argc, char** argv) {
    uint8_t uuid[16] = { 0 };

    if (argc == 2 && !strcmp(argv[1], "random")) {
        check_random();

        return finish("random device starts");
    }

    if (argc < 5) {
        fprintf(stderr, "usage: see luks_foreign_test.c\n");

        return 2;
    }

    if (strcmp(argv[2], "-"))
        parse_hex(argv[2], uuid, sizeof(uuid));

    for (int i = 4; i < argc; i++)
        check_image(argv[i], (unsigned)atoi(argv[1]), uuid, !strcmp(argv[3], "found"));

    return finish("foreign signatures");
}
