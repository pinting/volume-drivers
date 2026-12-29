// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests the limits of the device, alignment, unusual buffers and large transfers.

#include "blktest.h"

#define PAGE 4096
#define FENCE 0x5a

static HANDLE event;

static void expect(const char* what, bool write, uint64_t offset, DWORD size, uint8_t* data, bool should_work) {
    DWORD error;
    bool ok = try_io(write, offset, data, size, event, &error);

    printf("%-40s %s (error %lu)%s\n", what, ok ? "worked" : "failed", error, ok == should_work ? "" : "  <-- WRONG");

    if (ok != should_work)
        count_failure();
}

static void report_wrong(const char* what, DWORD detail, const char* problem, DWORD error) {
    printf("%s (%lu): %s (error %lu)  <-- WRONG\n", what, detail, problem, error);
    count_failure();
}

static void fill(uint8_t* data, size_t size, uint32_t salt) {
    for (size_t i = 0; i < size; i++)
        data[i] = (uint8_t)((i * 131 + (i >> 9) * 7 + salt) ^ (salt >> 8));
}

static void check_last_sector(uint8_t* data, uint8_t* saved) {
    DWORD size = device.sector_size;
    uint64_t last = device.size - size;

    expect("read last sector", false, last, size, saved, true);
    memset(data, 0xa5, size);
    expect("write last sector", true, last, size, data, true);
    expect("read it back", false, last, size, data + size, true);

    if (memcmp(data, data + size, size))
        report_wrong("last sector", size, "read back differs", 0);

    expect("restore last sector", true, last, size, saved, true);
}

static void check_bounds(uint8_t* data) {
    DWORD size = device.sector_size;
    uint64_t last = device.size - size;

    expect("read at the end", false, device.size, size, data, false);
    expect("write at the end", true, device.size, size, data, false);
    expect("read across the end", false, last, 2 * size, data, false);
    expect("write across the end", true, last, 2 * size, data, false);
    expect("read far beyond the end", false, device.size + (1ULL << 30), size, data, false);

    if (size > UNIT) {
        expect("read at a 512-byte offset", false, UNIT, size, data, false);
        expect("read 512 bytes", false, 0, UNIT, data, false);
        expect("write 512 bytes", true, 0, UNIT, data, false);
    }

    expect("read 1 MiB at 0", false, 0, MIB, data, true);
}

// Returns whether a request with an unaligned buffer has been refused, which is allowed.
static bool is_refused(const char* what, DWORD shift, DWORD error) {
    if (error != ERROR_INVALID_PARAMETER && error != ERROR_NOACCESS) {
        report_wrong(what, shift, "failed", error);

        return false;
    }

    printf("%s (%lu): refused (error %lu)\n", what, shift, error);

    return true;
}

static void write_odd(uint64_t offset, uint8_t* odd, uint8_t* aligned, DWORD size, DWORD shift) {
    const char* what = "write from a buffer off alignment";
    DWORD error;

    fill(odd, size, 0x1000 + shift);

    if (!try_io(true, offset, odd, size, event, &error)) {
        is_refused(what, shift, error);

        return;
    }

    if (!try_io(false, offset, aligned, size, event, &error) || memcmp(aligned, odd, size))
        report_wrong(what, shift, "the disk has other data", error);
    else
        printf("%s (%lu): exact\n", what, shift);
}

static bool is_filled(const uint8_t* from, const uint8_t* to) {
    for (; from < to; from++)
        if (*from != FENCE)
            return false;

    return true;
}

// Reads into an unaligned buffer within area, and checks that the bytes around it haven't changed.
static void read_odd(uint64_t offset, uint8_t* area, uint8_t* odd, uint8_t* aligned, DWORD size, DWORD shift) {
    const char* what = "read into a buffer off alignment";
    DWORD error;

    fill(aligned, size, 0x2000 + shift);

    if (!try_io(true, offset, aligned, size, event, &error)) {
        report_wrong("aligned write", shift, "failed", error);

        return;
    }

    memset(area, FENCE, 3 * PAGE + size);

    if (!try_io(false, offset, odd, size, event, &error))
        is_refused(what, shift, error);
    else if (memcmp(odd, aligned, size))
        report_wrong(what, shift, "wrong data", 0);
    else if (!is_filled(area, odd) || !is_filled(odd + size, odd + size + PAGE))
        report_wrong(what, shift, "bytes outside the buffer changed", 0);
    else
        printf("%s (%lu): exact\n", what, shift);
}

// Sends requests with unaligned buffers. The I/O manager refuses these if the device has an
// alignment requirement. If a request gets through, the data has to be correct, i.e. the driver
// can't assume that buffers are aligned or within one page when encrypting or decrypting.
static void check_odd_buffers(void) {
    static const DWORD shifts[] = { 1, 3, 8, 16, 511 }; // offsets from the start of a page
    // always crosses a page boundary
    const DWORD size = 3 * device.sector_size + (device.sector_size >= PAGE ? 0 : 2 * PAGE);
    const uint64_t offset = 8 * (uint64_t)device.sector_size;
    uint8_t* area = allocate(3 * MIB);
    uint8_t* saved = area + MIB;
    uint8_t* aligned = area + 2 * MIB;
    DWORD error;

    if (!try_io(false, offset, saved, size, event, &error)) {
        report_wrong("odd buffers", size, "saving the area failed", error);

        return;
    }

    for (size_t i = 0; i < ARRAYSIZE(shifts); i++) {
        uint8_t* odd = area + PAGE + shifts[i];

        write_odd(offset, odd, aligned, size, shifts[i]);
        read_odd(offset, area, odd, aligned, size, shifts[i]);
    }

    if (!try_io(true, offset, saved, size, event, &error))
        report_wrong("odd buffers", size, "restoring the area failed", error);

    VirtualFree(area, 0, MEM_RELEASE);
}

static void compare_big(const uint8_t* written, const uint8_t* read, DWORD size, uint64_t offset) {
    DWORD i = 0;

    while (i < size && written[i] == read[i])
        i++;

    if (i < size)
        report_wrong("big transfer", i, "read back differs from this byte", 0);
    else
        printf("%lu MiB transfer at %llu (not aligned to it): exact\n", size / MIB, offset);
}

// Does a single transfer that is too large for any lower disk, so the driver has to split it.
static void check_big_transfer(DWORD size) {
    const uint64_t middle = device.size / 2 / device.sector_size * device.sector_size;
    const uint64_t offset = device.size >= 4 * (uint64_t)size ? middle - device.sector_size : 0;
    uint8_t* saved;
    uint8_t* written;
    uint8_t* read;
    DWORD error;

    if (offset + size > device.size) {
        printf("%lu MiB transfer: the device is too small, skipped\n", size / MIB);

        return;
    }

    saved = allocate(size);
    written = allocate(size);
    read = allocate(size);

    fill(written, size, size);

    if (!try_io(false, offset, saved, size, event, &error))
        report_wrong("big transfer", size, "saving the area failed", error);
    else {
        if (!try_io(true, offset, written, size, event, &error) || !try_io(false, offset, read, size, event, &error))
            report_wrong("big transfer", size, "write and read back failed", error);
        else
            compare_big(written, read, size, offset);

        if (!try_io(true, offset, saved, size, event, &error))
            report_wrong("big transfer", size, "restoring the area failed", error);
    }

    VirtualFree(saved, 0, MEM_RELEASE);
    VirtualFree(written, 0, MEM_RELEASE);
    VirtualFree(read, 0, MEM_RELEASE);
}

int check_edges(const wchar_t* path) {
    uint8_t* data = allocate(MIB);
    uint8_t* saved = allocate(MIB);

    event = create_event(true);

    open_device(path);
    printf("INFO %llu bytes, %lu-byte sectors\n", device.size, device.sector_size);

    check_last_sector(data, saved);
    check_bounds(data);
    check_odd_buffers();
    check_big_transfer(16 * MIB);
    check_big_transfer(64 * MIB);

    return finish();
}
