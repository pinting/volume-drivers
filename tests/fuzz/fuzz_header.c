// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// libFuzzer targets: the input is the start of a device; libluks reads its header (fuzz_header, built with
// -DPARSE_ONLY) and then tries to unlock it with the passphrase the seed images use (fuzz_unlock).
//
// - LUKS2 headers carry a checksum, which random mutations would almost always break, so the fuzzer would never get
//   past it. In inputs of even length every LUKS2 binary header is signed again (with the checksum algorithm it names);
//   inputs of odd length are left alone, so the checksum checks get fuzzed too.
// - The device is the input followed by zeros, up to 64 MiB; reads beyond that fail.
// - The costs a header claims (PBKDF2 iterations, Argon2 memory and passes) are capped before unlocking, so one input
//   can't take seconds. The seed images' costs are below the caps for PBKDF2, so their unlocks still succeed and reach
//   the digest check.

#include "luks_user.h"

#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#define DEVICE_SIZE (64ull << 20)
#define HEADER_MIN 4096
#define SECOND_FIRST 0x4000 // where a second header may be: the powers of two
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

// Signs the LUKS2 binary header there again, if there is one.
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

    // an unlock that succeeded must give a key that the header accepts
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
