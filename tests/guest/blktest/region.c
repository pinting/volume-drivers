// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Writes or checks a range of bytes, without a model for the rest of the device.

#include "blktest.h"

static void compare(const uint8_t* data, uint64_t first, DWORD count, uint64_t generation) {
    uint8_t expected[UNIT];

    for (DWORD i = 0; i < count; i++) {
        fill_units(expected, first + i, 1, generation);

        if (memcmp(data + (size_t)i * UNIT, expected, UNIT))
            fail("unit %llu (byte %llu) differs from generation %llu\n", first + i, (first + i) * UNIT, generation);
    }
}

int use_region(const wchar_t* path, uint64_t generation, bool write, uint64_t offset, uint64_t length) {
    uint8_t* data = allocate(MIB);
    HANDLE event = create_event(true);
    uint64_t end = offset + length;

    open_device(path);
    printf("INFO %llu bytes, %lu-byte sectors\n", device.size, device.sector_size);

    if (length == 0 || offset % device.sector_size || length % device.sector_size || end < offset ||
        end > device.size) {
        printf("FATAL region %llu+%llu doesn't fit the device\n", offset, length);

        return 2;
    }

    for (uint64_t at = offset; at < end; at += MIB) {
        DWORD size = (DWORD)min(end - at, MIB);

        if (write)
            fill_units(data, at / UNIT, size / UNIT, generation);

        if (!do_io(write, at, data, size, event))
            break;

        if (!write)
            compare(data, at / UNIT, size / UNIT, generation);
    }

    if (write && !get_failures())
        flush_device();

    return finish();
}
