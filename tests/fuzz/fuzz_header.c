// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Two libFuzzer targets whose input is the start of a device. libluks reads its header
// (fuzz_header, built with -DPARSE_ONLY), and then tries to unlock it with the passphrase of the
// seed images (fuzz_unlock).
//
// - LUKS2 headers have a checksum. Random mutations would nearly always break this, and the fuzzer
//   would never get past it. So if the length of the input is even, we recalculate the checksum of
//   every LUKS2 binary header, using the algorithm that it specifies. If the length is odd we leave
//   them alone, which tests the checksum itself.
// - The input is followed by zeroes up to a size of 64 MiB. Reads beyond this fail.
// - We limit the costs in the header (iterations for PBKDF2, memory and passes for Argon2) before
//   unlocking, so that a single input can't take several seconds. For PBKDF2 those of the seed
//   images are below the limit, so they can still be unlocked and the digest gets checked.

#include "luks_user.h"

#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#define DEVICE_SIZE (64ull << 20)
#define HEADER_MIN 4096
#define SECOND_FIRST 0x4000 // the second header can be at any power of 2 from here
#define SECOND_LAST 0x400000

typedef struct {
    const uint8_t* data;
    size_t size;
} memory_device;

static int read_device(void* context, uint64_t offset, void* out, size_t size) {
    const memory_device* device = context;

    if (offset > DEVICE_SIZE || size > DEVICE_SIZE - offset)
        return -1;

    memset(out, 0, size);

    if (offset < device->size)
        memcpy(out, device->data + offset, device->size - offset < size ? device->size - offset : size);

    return 0;
}

static uint64_t read_big_endian(const uint8_t* p) {
    uint64_t value = 0;

    for (int i = 0; i < 8; i++)
        value = value << 8 | p[i];

    return value;
}

// Recalculates the checksum of the LUKS2 binary header at this address, if there is one.
static void sign_header(uint8_t* header, size_t size) {
    uint8_t* checksum = header + 448;
    char algorithm[33] = { 0 };
    uint64_t header_size;
    int hash;

    if (size < HEADER_MIN || (memcmp(header, "LUKS\xba\xbe", 6) && memcmp(header, "SKUL\xba\xbe", 6)))
        return;

    header_size = read_big_endian(header + 8);

    if (header_size < HEADER_MIN || header_size > size)
        return;

    memcpy(algorithm, header + 72, 32);

    hash = luks_hash_from_name(algorithm);

    if (!hash)
        return;

    memset(checksum, 0, 64);
    luks_hash(hash, header, (size_t)header_size, checksum);
}

static uint8_t* copy_signed(const uint8_t* data, size_t size) {
    uint8_t* copy = malloc(size);

    memcpy(copy, data, size);
    sign_header(copy, size);

    for (size_t offset = SECOND_FIRST; offset <= SECOND_LAST && offset < size; offset *= 2)
        sign_header(copy + offset, size - offset);

    return copy;
}

#ifdef PARSE_ONLY
static void unlock(luks_header* header, memory_device* device) {
}
#else
#define CAP(value, most) ((value) = (value) > (most) ? (most) : (value))

static void cap_costs(luks_header* header) {
    for (int i = 0; i < header->num_slots; i++) {
        luks_kdf* kdf = &header->slots[i].kdf;

        CAP(kdf->iterations, 1000);
        CAP(kdf->memory, 1024);
        CAP(kdf->time, 2);
        CAP(kdf->cpus, 2);
    }

    for (int i = 0; i < header->num_digests; i++)
        CAP(header->digests[i].iterations, 1000);
}

static void unlock(luks_header* header, memory_device* device) {
    static const char passphrase[] = "correct horse battery staple";
    uint8_t key[LUKS_MAX_KEY];
    uint32_t key_size = 0;
    int slot = -1;

    cap_costs(header);

    if (luks_unlock(header, read_device, device, (const uint8_t*)passphrase, sizeof(passphrase) - 1, -1, key,
                    &key_size, &slot))
        return;

    // if this unlocked the volume, the key has to match the header
    if (key_size == 0 || key_size > LUKS_MAX_KEY || luks_verify_key(header, key, key_size))
        abort();
}
#endif

int LLVMFuzzerTestOneInput(const uint8_t* data, size_t size) {
    bool sign = size % 2 == 0 && size >= HEADER_MIN;
    uint8_t* copy = sign ? copy_signed(data, size) : NULL;
    memory_device device = { .data = copy ? copy : data, .size = size };
    luks_header* header = calloc(1, sizeof(*header));
    char error[256];

    if (!luks_read_header(read_device, &device, size % 3 ? 0 : DEVICE_SIZE, header, error, sizeof(error)))
        unlock(header, &device);

    free(header);
    free(copy);

    return 0;
}
