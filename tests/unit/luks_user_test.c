// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests libluks (luks/src/lib) using known answers. This covers the hashes, PBKDF2, base64, JSON
// and the anti-forensic splitter. Like the tests with images (luks_images_test.c), it's run by
// run_host_tests.sh.

#include "check.h"
#include "luks_crypto.h"
#include "luks_user.h"

#define STRIPES 4000

static void write_hex(const uint8_t* data, size_t size, char* out) {
    for (size_t i = 0; i < size; i++)
        sprintf(out + i * 2, "%02x", data[i]);

    out[size * 2] = 0;
}

static void test_hashes(void) {
    static const struct {
        int hash;
        const char* message;
        const char* digest;
    } vectors[] = {
        { LUKS_HASH_SHA1, "abc", "a9993e364706816aba3e25717850c26c9cd0d89d" },
        { LUKS_HASH_SHA1, "", "da39a3ee5e6b4b0d3255bfef95601890afd80709" },
        { LUKS_HASH_SHA1, "abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq",
          "84983e441c3bd26ebaae4aa1f95129e5e54670f1" },
        { LUKS_HASH_SHA256, "abc", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" },
        { LUKS_HASH_SHA256, "", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" },
        { LUKS_HASH_SHA256, "abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq",
          "248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1" },
        { LUKS_HASH_SHA512, "abc",
          "ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a2192992a274fc1a836ba3c23a3feebbd"
          "454d4423643ce80e2a9ac94fa54ca49f" },
        { LUKS_HASH_SHA512, "",
          "cf83e1357eefb8bdf1542850d66d8007d620e4050b5715dc83f4a921d36ce9ce47d0d13c5d85f2b0ff8318d2877eec2f"
          "63b931bd47417a81a538327af927da3e" },
        { LUKS_HASH_SHA512,
          "abcdefghbcdefghicdefghijdefghijkefghijklfghijklmghijklmn"
          "hijklmnoijklmnopjklmnopqklmnopqrlmnopqrsmnopqrstnopqrstu",
          "8e959b75dae313da8cf4f72814fc143f8f7779c6eb9f7fa17299aeadb6889018501d289e4900f7e4331b99dec4b5433a"
          "c7d329eeb6dd26545e96e55b874be909" },
    };

    for (size_t i = 0; i < COUNT(vectors); i++) {
        int hash = vectors[i].hash;
        const char* message = vectors[i].message;
        uint8_t digest[64];
        char hex[129];

        luks_hash(hash, message, strlen(message), digest);
        write_hex(digest, luks_hash_len(hash), hex);
        CHECK(!strcmp(hex, vectors[i].digest), "%s(\"%s\") = %s", luks_hash_name(hash), message, hex);
    }
}

static void hash_million(int hash, uint8_t* digest) {
    uint8_t letters[1000];
    luks_hash_ctx context;
    size_t left = 1000000, step = 1;

    memset(letters, 'a', sizeof(letters));
    luks_hash_init(&context, hash);

    // use pieces of odd sizes to test the buffering
    while (left) {
        size_t size = step < left ? step : left;

        luks_hash_update(&context, letters, size);

        left -= size;
        step = (step * 7 + 3) % 997 + 1;
    }

    luks_hash_final(&context, digest);
}

static void test_long_hashes(void) {
    static const struct {
        int hash;
        const char* digest;
    } vectors[] = {
        { LUKS_HASH_SHA1, "34aa973cd4c4daa4f61eeb2bdbad27316534016f" },
        { LUKS_HASH_SHA256, "cdc76e5c9914fb9281a1c7e284d73e67f1809a48a497200e046d39ccc7112cd0" },
        { LUKS_HASH_SHA512,
          "e718483d0ce769644e2e42c7bc15b4638e1f98b13b2044285632a803afa973ebde0ff244877ea60a4cb0432ce577c31b"
          "eb009c5c2c49aa2e4eadb217ad8cc09b" },
    };

    for (size_t i = 0; i < COUNT(vectors); i++) {
        uint8_t digest[64];
        char hex[129];

        hash_million(vectors[i].hash, digest);
        write_hex(digest, luks_hash_len(vectors[i].hash), hex);
        CHECK(!strcmp(hex, vectors[i].digest), "million a %s = %s", luks_hash_name(vectors[i].hash), hex);
    }
}

static void test_pbkdf2(void) {
    static const struct {
        int hash;
        const char* password;
        size_t password_size;
        const char* salt;
        size_t salt_size;
        uint32_t iterations;
        const char* key;
    } vectors[] = {
        // RFC 6070
        { LUKS_HASH_SHA1, "password", 8, "salt", 4, 1, "0c60c80f961f0e71f3a9b524af6012062fe037a6" },
        { LUKS_HASH_SHA1, "password", 8, "salt", 4, 4096, "4b007901b765489abead49d926f721d065a429c1" },
        { LUKS_HASH_SHA1, "passwordPASSWORDpassword", 24, "saltSALTsaltSALTsaltSALTsaltSALTsalt", 36, 4096,
          "3d2eec4fe41c849b80c8d83662c0e44a8b291a964cf2f07038" },
        { LUKS_HASH_SHA1, "pass\0word", 9, "sa\0lt", 5, 4096, "56fa6aa75548099dcc37d7f03425e0c3" },
        // RFC 7914 section 11 / common SHA-256 vectors
        { LUKS_HASH_SHA256, "passwd", 6, "salt", 4, 1,
          "55ac046e56e3089fec1691c22544b605f94185216dde0465e68b9d57c20dacbc49ca9cccf179b645991664b39d77ef31"
          "7c71b845b1e30bd509112041d3a19783" },
        { LUKS_HASH_SHA256, "password", 8, "salt", 4, 4096,
          "c5e478d59288c841aa530db6845c4c8d962893a001ce4e11a4963873aa98134a" },
        // SHA-512
        { LUKS_HASH_SHA512, "password", 8, "salt", 4, 1,
          "867f70cf1ade02cff3752599a3a53dc4af34c7a669815ae5d513554e1c8cf252c02d470a285a0501bad999bfe943c08f"
          "050235d7d68b1da55e63f73b60a57fce" },
        { LUKS_HASH_SHA512, "passwordPASSWORDpassword", 24, "saltSALTsaltSALTsaltSALTsaltSALTsalt", 36, 4096,
          "8c0511f4c6e597c6ac6315d8f0362e225f3c501495ba23b868c005174dc4ee71115b59f9e60cd9532fa33e0f75aefe30"
          "225c583a186cd82bd4daea9724a3d3b8" },
    };

    for (size_t i = 0; i < COUNT(vectors); i++) {
        size_t size = strlen(vectors[i].key) / 2;
        uint8_t key[64];
        char hex[129];
        int err = luks_pbkdf2(vectors[i].hash, (const uint8_t*)vectors[i].password, vectors[i].password_size,
                              (const uint8_t*)vectors[i].salt, vectors[i].salt_size, vectors[i].iterations, key, size);

        CHECK(err == LUKS_OK, "pbkdf2 failed: %d", err);
        write_hex(key, size, hex);
        CHECK(!strcmp(hex, vectors[i].key), "pbkdf2 %s vector %zu = %s", luks_hash_name(vectors[i].hash), i, hex);
    }
}

static void test_base64(void) {
    static const struct {
        const char* text;
        const char* data;
    } good[] = { { "Zm9vYmFy", "foobar" }, { "Zm9vYg==", "foob" }, { "Zm9vYmE=", "fooba" }, { "", "" } };
    static const struct {
        const char* text;
        const char* why;
    } bad[] = {
        { "Zm9vYmF", "a bad length" },
        { "Zm=vYmFy", "inner padding" },
        { "Zm9v====", "too much padding" },
        { "Zm9v!mFy", "a bad character" },
    };
    uint8_t out[64];
    size_t size;

    for (size_t i = 0; i < COUNT(good); i++) {
        int err = luks_base64_decode(good[i].text, out, sizeof(out), &size);

        CHECK(!err && size == strlen(good[i].data) && !memcmp(out, good[i].data, size), "base64 %s", good[i].text);
    }

    for (size_t i = 0; i < COUNT(bad); i++)
        CHECK(luks_base64_decode(bad[i].text, out, sizeof(out), &size), "base64 with %s accepted", bad[i].why);

    CHECK(luks_base64_decode("Zm9vYmFy", out, 5, &size), "base64 that doesn't fit accepted");
}

static bool parse_json(luks_json_doc* document, const char* text, size_t size) {
    char error[96];

    return luks_json_parse(document, text, size, error, sizeof(error));
}

static void test_json_syntax(void) {
    static const char* const good[] = {
        "{}", "[]", "{\"a\":1}", " { \"a\" : [1, -2, 3.5e2, true, false, null, \"x\\u00e9\\ud83d\\ude00\\n\"] } ",
        "\"str\"", "0", "-0", "{\"a\":{\"b\":{\"c\":[[[]]]}}}", "{\"k\":\"\xc3\xa9\xe2\x9c\x93\"}",
    };
    static const char* const bad[] = {
        "", "{", "{\"a\"}", "{\"a\":}", "{\"a\":1,}", "[1,]", "{\"a\":1}x", "01", "1.", "-", "\"\\x\"", "\"a",
        "{\"a\":1,\"a\":2}", "\"\\u0000\"", "\"\\ud800\"", "\"\\udc00x\"", "\"\xc0\xaf\"", "\"\xed\xa0\x80\"",
        "\"\x01\"", "tru", "nul", "[[[[[[[[[[[[[[[[[[[[1]]]]]]]]]]]]]]]]]]]", "{a:1}", "'x'",
    };
    luks_json_doc document;

    for (size_t i = 0; i < COUNT(good); i++) {
        bool ok = parse_json(&document, good[i], strlen(good[i]));

        CHECK(ok, "valid JSON rejected: %s", good[i]);

        if (ok)
            luks_json_free(&document);
    }

    for (size_t i = 0; i < COUNT(bad); i++) {
        bool ok = parse_json(&document, bad[i], strlen(bad[i]));

        CHECK(!ok, "invalid JSON accepted: %s", bad[i]);

        if (ok)
            luks_json_free(&document);
    }
}

static void test_json_values(void) {
    static const char text[] = "{\"s\":\"12345678901234567890\",\"big\":\"18446744073709551616\",\"i\":-5,\"f\":1.5,"
                               "\"u\":\"x\\u00e9\"}\0garbage";
    luks_json_doc document;
    const luks_json* root;
    const char* string;
    char error[96];
    uint64_t big;
    int64_t number;

    root = luks_json_parse(&document, text, sizeof(text) - 1, error, sizeof(error));

    CHECK(root, "JSON with a 0 at its end rejected: %s", error);

    if (!root)
        return;

    CHECK(luks_json_get_u64_string(root, "s", &big) && big == 12345678901234567890ULL, "a u64 in a string");
    CHECK(!luks_json_get_u64_string(root, "big", &big), "a u64 that is too big accepted");
    CHECK(luks_json_get_int(root, "i", &number) && number == -5, "an int");
    CHECK(!luks_json_get_int(root, "f", &number), "a float accepted as an int");

    string = luks_json_get_string(root, "u");

    CHECK(string && !strcmp(string, "x\xc3\xa9"), "a Unicode escape");
    luks_json_free(&document);
}

static void test_splitter(void) {
    static uint8_t noise[64 * STRIPES], split[64 * STRIPES];
    uint8_t key[64], merged[64];

    for (size_t i = 0; i < sizeof(key); i++)
        key[i] = (uint8_t)(i * 31 + 7);

    for (size_t i = 0; i < sizeof(noise); i++)
        noise[i] = (uint8_t)(i * 2654435761u >> 13);

    for (int hash = LUKS_HASH_SHA1; hash <= LUKS_HASH_SHA512; hash++) {
        for (size_t size = 16; size <= 64; size += 8) {
            CHECK(!luks_af_split(key, split, size, STRIPES, hash, noise), "splitting");

            CHECK(!luks_af_merge(split, merged, size, STRIPES, hash) && !memcmp(merged, key, size),
                  "splitting and merging with %s, %zu bytes", luks_hash_name(hash), size);
        }
    }

    CHECK(!luks_af_merge(split, merged, 64, 1, LUKS_HASH_SHA256) && !memcmp(merged, split, 64),
          "merging 1 stripe changes it");
}

int main(void) {
    luks_crypto_detect_cpu();
    test_hashes();
    test_long_hashes();
    test_pbkdf2();
    test_base64();
    test_json_syntax();
    test_json_values();
    test_splitter();

    return finish("libluks");
}
