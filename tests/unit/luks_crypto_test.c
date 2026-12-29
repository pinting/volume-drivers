// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests the driver's implementation of AES (luks/src/common/luks_crypto.c) using known answers, and
// compares the different versions. This is run by run_host_tests.sh. It includes the source file,
// so that it can use its static functions and variables, such as the CPU's features.

#include "luks_crypto.c"

#include <inttypes.h>
#include <stdlib.h>

#include "check.h"

#define BLOCK 16
#define BLOCKS 9

typedef struct {
    char mode[32];
    unsigned sector_size;
    uint64_t iv;
    uint8_t key[64];
    size_t key_size;
    uint8_t* plain;
    uint8_t* encrypted;
    uint8_t* buffer;
    size_t size;
} vector;

// Multiplies in GF(2^8).
static uint8_t multiply(uint8_t a, uint8_t b) {
    uint8_t product = 0;

    for (; b; b >>= 1) {
        if (b & 1)
            product ^= a;

        a = (uint8_t)(a << 1 ^ (a & 0x80 ? 0x1b : 0));
    }

    return product;
}

static uint8_t rotate(uint8_t value, int bits) {
    return (uint8_t)(value << bits | value >> (8 - bits));
}

// Calculates the S-box as defined in FIPS 197.
static uint8_t substitute(uint8_t value) {
    uint8_t inverse = 0;

    for (int i = 1; i < 256; i++)
        if (multiply(value, (uint8_t)i) == 1)
            inverse = (uint8_t)i;

    return inverse ^ rotate(inverse, 1) ^ rotate(inverse, 2) ^ rotate(inverse, 3) ^ rotate(inverse, 4) ^ 0x63;
}

static void test_sbox(void) {
    uint8_t bytes[64];

    for (int start = 0; start < 256; start += 64) {
        for (int i = 0; i < 64; i++)
            bytes[i] = (uint8_t)(start + i);

        sub_bytes_ct(bytes, 64, false);

        for (int i = 0; i < 64; i++)
            CHECK(bytes[i] == substitute((uint8_t)(start + i)), "sbox(%02x) = %02x", start + i, bytes[i]);

        sub_bytes_ct(bytes, 64, true);

        for (int i = 0; i < 64; i++)
            CHECK(bytes[i] == start + i, "the inverse of sbox(%02x) = %02x", start + i, bytes[i]);
    }
}

static void test_partial_sbox(void) {
    for (int size = 1; size <= 64; size++) {
        uint8_t bytes[64];

        for (int i = 0; i < size; i++)
            bytes[i] = (uint8_t)(i * 37 + size);

        sub_bytes_ct(bytes, size, false);

        for (int i = 0; i < size; i++)
            CHECK(bytes[i] == substitute((uint8_t)(i * 37 + size)), "sbox of %d bytes, byte %d", size, i);
    }
}

static void test_fips197(bool hardware) {
    static const struct {
        unsigned key_size;
        const char* encrypted;
    } vectors[] = {
        { 16, "69c4e0d86a7b0430d8cdb78070b4c55a" },
        { 24, "dda97ca4864cdfe06eaf70a0ec0d7191" },
        { 32, "8ea2b7ca516745bfeafc49904b496089" },
    };
    uint8_t key[32], plain[BLOCK], encrypted[BLOCK], out[BLOCK];
    uint8_t round_keys[LUKS_AES_RK_BYTES], inverse_keys[LUKS_AES_RK_BYTES];

    for (int i = 0; i < 32; i++)
        key[i] = (uint8_t)i;

    for (int i = 0; i < BLOCK; i++)
        plain[i] = (uint8_t)(i * 0x11);

    for (size_t i = 0; i < COUNT(vectors); i++) {
        unsigned rounds = luks_aes_expand_key(round_keys, key, vectors[i].key_size);

        parse_hex(vectors[i].encrypted, encrypted, sizeof(encrypted));
        luks_aes_make_dec_key(inverse_keys, round_keys, rounds);

        luks_aes_encrypt_blocks(round_keys, rounds, plain, out, 1, hardware);
        CHECK(!memcmp(out, encrypted, BLOCK), "FIPS 197 AES-%u encrypt (hw=%d)", vectors[i].key_size * 8, hardware);

        luks_aes_decrypt_blocks(round_keys, inverse_keys, rounds, encrypted, out, 1, hardware);
        CHECK(!memcmp(out, plain, BLOCK), "FIPS 197 AES-%u decrypt (hw=%d)", vectors[i].key_size * 8, hardware);
    }
}

// Compares the hardware versions with the software one, for 1 to 9 blocks.
static void test_many_blocks(void) {
    uint8_t key[32], round_keys[LUKS_AES_RK_BYTES], inverse_keys[LUKS_AES_RK_BYTES];
    uint8_t plain[BLOCK * BLOCKS], software[BLOCK * BLOCKS], hardware[BLOCK * BLOCKS], back[BLOCK * BLOCKS];
    unsigned rounds;

    for (size_t i = 0; i < sizeof(key); i++)
        key[i] = (uint8_t)(i * 7 + 3);

    for (size_t i = 0; i < sizeof(plain); i++)
        plain[i] = (uint8_t)(i * 13 + 1);

    rounds = luks_aes_expand_key(round_keys, key, sizeof(key));

    luks_aes_make_dec_key(inverse_keys, round_keys, rounds);

    for (int count = 1; count <= BLOCKS; count++) {
        luks_aes_encrypt_blocks(round_keys, rounds, plain, software, count, false);
        luks_aes_encrypt_blocks(round_keys, rounds, plain, hardware, count, true);
        CHECK(!memcmp(software, hardware, count * BLOCK), "encrypting %d blocks", count);

        luks_aes_decrypt_blocks(round_keys, inverse_keys, rounds, software, back, count, false);
        CHECK(!memcmp(back, plain, count * BLOCK), "decrypting %d blocks (software)", count);

        luks_aes_decrypt_blocks(round_keys, inverse_keys, rounds, software, back, count, true);
        CHECK(!memcmp(back, plain, count * BLOCK), "decrypting %d blocks (hardware)", count);
    }
}

static void test_arguments(void) {
    static const struct {
        const char* what;
        uint32_t cipher;
        uint32_t mode;
        uint32_t sector_size;
        uint32_t key_size;
    } bad[] = {
        { "cipher", 2, LUKS_MODE_XTS_PLAIN64, 512, 64 },
        { "mode", LUKS_CIPHER_AES, 9, 512, 32 },
        { "small sector size", LUKS_CIPHER_AES, LUKS_MODE_XTS_PLAIN64, 256, 64 },
        { "big sector size", LUKS_CIPHER_AES, LUKS_MODE_XTS_PLAIN64, 8192, 64 },
        { "XTS key", LUKS_CIPHER_AES, LUKS_MODE_XTS_PLAIN64, 512, 16 },
        { "CBC key", LUKS_CIPHER_AES, LUKS_MODE_CBC_PLAIN64, 512, 64 },
    };
    uint8_t key[64] = { 0 };
    luks_crypto_ctx context;

    for (size_t i = 0; i < COUNT(bad); i++)
        CHECK(luks_crypto_init(&context, bad[i].cipher, bad[i].mode, bad[i].sector_size, key, bad[i].key_size),
              "a bad %s accepted", bad[i].what);

    CHECK(!luks_crypto_init(&context, LUKS_CIPHER_AES, LUKS_MODE_CBC_ESSIV_SHA256, 4096, key, 32),
          "a good ESSIV refused");

    CHECK(context.iv_step == 8, "the step of the IV is %u", (unsigned)context.iv_step);
}

static uint32_t parse_mode(const char* name) {
    if (!strcmp(name, "xts"))
        return LUKS_MODE_XTS_PLAIN64;

    if (!strcmp(name, "cbc-plain64"))
        return LUKS_MODE_CBC_PLAIN64;

    return LUKS_MODE_CBC_ESSIV_SHA256;
}

static void check_pass(const vector* v, const luks_crypto_ctx* context, bool hardware, const char* how) {
    luks_crypto_encrypt_sectors(context, v->iv, v->plain, v->buffer, v->size, hardware);
    CHECK(!memcmp(v->buffer, v->encrypted, v->size), "encrypt %s", how);

    luks_crypto_decrypt_sectors(context, v->iv, v->encrypted, v->buffer, v->size, hardware);
    CHECK(!memcmp(v->buffer, v->plain, v->size), "decrypt %s", how);

    // in place
    luks_crypto_encrypt_sectors(context, v->iv, v->buffer, v->buffer, v->size, hardware);
    CHECK(!memcmp(v->buffer, v->encrypted, v->size), "in-place encrypt %s", how);

    luks_crypto_decrypt_sectors(context, v->iv, v->buffer, v->buffer, v->size, hardware);
    CHECK(!memcmp(v->buffer, v->plain, v->size), "in-place decrypt %s", how);
}

static void check_vector(const vector* v) {
    static const char* const ways[] = { "software", "AES-NI", "VAES" };
    const bool wide = have_vaes;
    int count = have_aesni ? wide ? 3 : 2 : 1;
    luks_crypto_ctx context;
    int err = luks_crypto_init(&context, LUKS_CIPHER_AES, parse_mode(v->mode), v->sector_size, v->key,
                               (uint32_t)v->key_size);

    CHECK(!err, "init %s, %zu-byte key: %d", v->mode, v->key_size, err);

    for (int way = 0; way < count; way++) {
        char how[128];

        have_vaes = way == 2;

        snprintf(how, sizeof(how), "%s ss=%u iv=%" PRIu64 " keylen=%zu (%s)", v->mode, v->sector_size, v->iv,
                 v->key_size, ways[way]);

        check_pass(v, &context, way > 0, how);
    }

    have_vaes = wide;

    luks_crypto_wipe(&context);
}

// Parses and checks a line in the form MODE SECTOR_SIZE IV KEY PLAIN ENCRYPTED. Returns false if it
// isn't one.
static bool check_line(const char* line) {
    size_t length = strlen(line) + 1;
    char* key = malloc(length);
    char* plain = malloc(length);
    char* encrypted = malloc(length);
    vector v = { .plain = malloc(length), .encrypted = malloc(length), .buffer = malloc(length) };
    bool ok = sscanf(line, "%31s %u %" SCNu64 " %s %s %s", v.mode, &v.sector_size, &v.iv, key, plain, encrypted) == 6;

    if (ok) {
        v.key_size = parse_hex(key, v.key, sizeof(v.key));
        v.size = parse_hex(plain, v.plain, length);

        CHECK(parse_hex(encrypted, v.encrypted, length) == v.size && v.size % v.sector_size == 0, "a vector's length");
        check_vector(&v);
    }

    free(key);
    free(plain);
    free(encrypted);
    free(v.plain);
    free(v.encrypted);
    free(v.buffer);

    return ok;
}

static void test_vectors(const char* path) {
    FILE* file = fopen(path, "r");
    char* line = NULL;
    size_t capacity = 0;
    int count = 0;

    if (!file) {
        perror(path);
        exit(2);
    }

    while (getline(&line, &capacity, file) > 0)
        count += check_line(line);

    free(line);
    fclose(file);

    CHECK(count, "no vectors in %s", path);
    printf("%d vectors\n", count);
}

int main(int argc, char** argv) {
    luks_crypto_detect_cpu();
    printf("AES-NI: %s, VAES: %s\n", have_aesni ? "yes" : "no", have_vaes ? "yes" : "no");

    test_sbox();
    test_partial_sbox();
    test_fips197(false);

    if (have_aesni) {
        test_fips197(true);
        test_many_blocks();
    }

    test_arguments();

    if (argc > 1)
        test_vectors(argv[1]);

    return finish("crypto engine");
}
