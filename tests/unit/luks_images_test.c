// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests libluks (luks/src/lib) with real headers, using all images in the manifest that
// tests/cmd/unitgen has created with cryptsetup. A line in the manifest consists of NAME=VALUE
// pairs, which are the file, the expected result (ok, nokey, format, unsupported), the passphrase,
// and what we know about the header, the key and the data.

#include <inttypes.h>
#include <stdlib.h>

#include "check.h"
#include "luks_crypto.h"
#include "luks_user.h"

#define VALUE_SIZE 2048

typedef struct {
    const char* line; // current line of the manifest
    const char* name;
    FILE* file;
    uint64_t size;
    luks_header header;
} image;

typedef struct {
    uint8_t key[LUKS_MAX_KEY];
    uint32_t size;
    int slot;
} unlocked;

static int read_image(void* context, uint64_t offset, void* out, size_t size) {
    image* i = context;

    if (offset > i->size || size > i->size - offset || fseeko(i->file, (off_t)offset, SEEK_SET))
        return -1;

    return fread(out, 1, size, i->file) == size ? 0 : -1;
}

// Finds a value in a line. Returns false if it isn't there.
static bool find_value(const char* line, const char* name, char* out, size_t size) {
    size_t length = strlen(name);

    for (const char* pair = line; pair; pair = strchr(pair, ' ')) {
        pair += *pair == ' ';

        if (strncmp(pair, name, length) || pair[length] != '=')
            continue;

        pair += length + 1;
        snprintf(out, size, "%.*s", (int)strcspn(pair, " \n"), pair);

        return true;
    }

    return false;
}

static void check_number(const image* i, const char* name, uint64_t number) {
    char value[VALUE_SIZE];

    if (find_value(i->line, name, value, sizeof(value)))
        CHECK(number == strtoull(value, NULL, 10), "%s: %s is %" PRIu64 ", not %s", i->name, name, number, value);
}

static void check_text(const image* i, const char* name, const char* text) {
    char value[VALUE_SIZE];

    if (find_value(i->line, name, value, sizeof(value)))
        CHECK(!strcmp(text, value), "%s: %s is '%s', not '%s'", i->name, name, text, value);
}

static void check_header(const image* i) {
    check_number(i, "version", i->header.version);
    check_text(i, "cipher", i->header.cipher_spec);
    check_number(i, "sector", i->header.sector_size);
    check_number(i, "offset", i->header.payload_offset);
    check_number(i, "ivtweak", i->header.iv_tweak);
    check_text(i, "label", i->header.label);
}

static void check_key(const image* i, const unlocked* u) {
    char value[VALUE_SIZE];
    uint8_t key[LUKS_MAX_KEY];
    size_t size;

    if (!find_value(i->line, "key", value, sizeof(value)))
        return;

    size = parse_hex(value, key, sizeof(key));

    CHECK(size == u->size && !memcmp(u->key, key, size), "%s: another volume key", i->name);
    CHECK(luks_verify_key(&i->header, u->key, u->size) == LUKS_OK, "%s: the key isn't accepted", i->name);

    key[0] ^= 1;

    CHECK(luks_verify_key(&i->header, key, u->size) == LUKS_ERR_NOKEY, "%s: a wrong key is accepted", i->name);
}

static void check_data(image* i, const unlocked* u) {
    char value[VALUE_SIZE];
    uint8_t expected[32], digest[32];
    size_t size = 65536;
    luks_crypto_ctx context;
    uint8_t* data;
    int err;

    if (find_value(i->line, "ptlen", value, sizeof(value)))
        size = strtoul(value, NULL, 10);

    if (!find_value(i->line, "ptsha", value, sizeof(value)))
        return;

    parse_hex(value, expected, sizeof(expected));

    data = malloc(size);
    err = luks_crypto_init(&context, i->header.cipher, i->header.mode, i->header.sector_size, u->key, u->size);

    CHECK(!err, "%s: luks_crypto_init: %d", i->name, err);
    CHECK(!read_image(i, i->header.payload_offset, data, size), "%s: can't read the data", i->name);

    luks_crypto_decrypt_sectors(&context, i->header.iv_tweak, data, data, size, luks_crypto_have_hw());
    luks_hash(LUKS_HASH_SHA256, data, size, digest);
    CHECK(!memcmp(digest, expected, sizeof(digest)), "%s: the data is decrypted wrongly", i->name);

    luks_crypto_wipe(&context);
    free(data);
}

static int unlock(image* i, unlocked* u) {
    char value[VALUE_SIZE];
    uint8_t passphrase[VALUE_SIZE / 2];
    size_t size = 0;
    int slot = -1;

    if (find_value(i->line, "pass", value, sizeof(value)))
        size = parse_hex(value, passphrase, sizeof(passphrase));

    if (find_value(i->line, "slot", value, sizeof(value)))
        slot = atoi(value);

    return luks_unlock(&i->header, read_image, i, passphrase, size, slot, u->key, &u->size, &u->slot);
}

static void check_unsupported(image* i) {
    unlocked u = { 0 };
    int err = unlock(i, &u);

    CHECK(i->header.unsupported[0], "%s: supported", i->name);
    CHECK(err == LUKS_ERR_UNSUPPORTED, "%s: unlocking it returned %d", i->name, err);
    printf("  %-36s unsupported: %s\n", i->name, i->header.unsupported);
}

static void check_supported(image* i, const char* expected) {
    unlocked u = { .slot = -1 };
    int err;

    CHECK(!i->header.unsupported[0], "%s: unsupported: %s", i->name, i->header.unsupported);
    check_header(i);

    err = unlock(i, &u);

    if (!strcmp(expected, "nokey")) {
        CHECK(err == LUKS_ERR_NOKEY, "%s: a wrong passphrase gave %d", i->name, err);

        return;
    }

    CHECK(err == LUKS_OK, "%s: unlocking it: %s", i->name, luks_strerror(err));

    if (err)
        return;

    check_key(i, &u);
    check_number(i, "slot_used", (uint64_t)u.slot);
    check_data(i, &u);

    printf("  %-36s ok (LUKS%d %s, %u-bit key, %u-byte sectors, slot %d)\n", i->name, i->header.version,
           i->header.cipher_spec, u.size * 8, i->header.sector_size, u.slot);
}

static void check_image(image* i, const char* expected) {
    char error[256] = "";
    int err = luks_read_header(read_image, i, i->size, &i->header, error, sizeof(error));

    if (!strcmp(expected, "format")) {
        CHECK(err == LUKS_ERR_FORMAT, "%s: a damaged header gave %d (%s)", i->name, err, error);

        return;
    }

    CHECK(err == LUKS_OK, "%s: luks_read_header: %d (%s)", i->name, err, error);

    if (err)
        return;

    if (!strcmp(expected, "unsupported"))
        check_unsupported(i);
    else
        check_supported(i, expected);
}

static void open_image(const char* line, const char* path, const char* expected) {
    static image i;
    const char* slash = strrchr(path, '/');

    i = (image){ .line = line, .name = slash ? slash + 1 : path, .file = fopen(path, "rb") };

    CHECK(i.file, "can't open %s", path);

    if (!i.file)
        return;

    fseeko(i.file, 0, SEEK_END);

    i.size = (uint64_t)ftello(i.file);

    check_image(&i, expected);
    fclose(i.file);
}

int main(int argc, char** argv) {
    FILE* manifest = argc == 2 ? fopen(argv[1], "r") : NULL;
    char line[8192], path[VALUE_SIZE], expected[32];
    int count = 0;

    if (!manifest) {
        fprintf(stderr, "usage: luks_images_test MANIFEST\n");

        return 2;
    }

    luks_crypto_detect_cpu();

    while (fgets(line, sizeof(line), manifest)) {
        if (!find_value(line, "file", path, sizeof(path)) || !find_value(line, "expect", expected, sizeof(expected)))
            continue;

        open_image(line, path, expected);

        count++;
    }

    fclose(manifest);
    CHECK(count, "the manifest has no images");
    printf("%d images\n", count);

    return finish("libluks on images");
}
