// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests creating containers (luks/src/lib/luks_create.c): luks_create_test IMAGE SECTOR_SIZE KDF. The passphrase
// is "Straße 7". The image is filled with old data first, and is then also opened by cryptsetup, see
// run_host_tests.sh.

#include <fcntl.h>
#include <stdlib.h>
#include <sys/random.h>
#include <sys/stat.h>
#include <unistd.h>

#include "check.h"
#include "luks_user.h"

static const char passphrase[] = "Stra\xc3\x9f" "e 7";

typedef struct {
    int fd;
    long left;          // writes until one fails, or -1
    uint64_t last;      // offset of the last write
} disk;

static int write_disk(void* ctx, uint64_t offset, const void* data, size_t len) {
    disk* d = ctx;

    CHECK(offset % 4096 == 0 && len % 4096 == 0 && offset + len <= LUKS_NEW_DATA_OFFSET, "write of %zu bytes at %llu", len,
          (unsigned long long)offset);

    if (d->left >= 0 && d->left-- == 0)
        return -1;

    d->last = offset;

    return pwrite(d->fd, data, len, (off_t)offset) != (ssize_t)len;
}

static int flush_disk(void* ctx) {
    (void)ctx;

    return 0;
}

static int get_random(void* out, size_t len) {
    for (size_t done = 0; done < len;) {
        ssize_t n = getrandom((uint8_t*)out + done, len - done, 0);

        if (n <= 0)
            return -1;

        done += (size_t)n;
    }

    return 0;
}

static int read_disk(void* ctx, uint64_t offset, void* buf, size_t len) {
    return pread(((disk*)ctx)->fd, buf, len, (off_t)offset) != (ssize_t)len;
}

static void test_base64(void) {
    static const char* const pairs[][2] = {
        { "", "" }, { "f", "Zg==" }, { "fo", "Zm8=" }, { "foo", "Zm9v" }, { "foob", "Zm9vYg==" }, { "fooba", "Zm9vYmE=" },
        { "foobar", "Zm9vYmFy" }, { "\xff\xfe\xfb", "//77" },
    };

    for (size_t i = 0; i < COUNT(pairs); i++) {
        char out[16];

        luks_base64_encode((const uint8_t*)pairs[i][0], strlen(pairs[i][0]), out);
        CHECK(!strcmp(out, pairs[i][1]), "base64 of \"%s\" is %s", pairs[i][0], out);
    }
}

static void check_container(disk* d, uint64_t size, const luks_new_options* o, const uint8_t* key) {
    luks_header* hdr = calloc(1, sizeof(*hdr));
    uint8_t found[LUKS_MAX_KEY];
    char err[256] = "";
    uint32_t len = 0;
    int slot = -1, r;

    r = luks_read_header(read_disk, d, size, hdr, err, sizeof(err));
    CHECK(r == LUKS_OK && !hdr->unsupported[0], "reading the header: %d %s %s", r, err, hdr->unsupported);
    CHECK(hdr->primary_valid && hdr->secondary_valid, "copies of the header: %d, %d", hdr->primary_valid, hdr->secondary_valid);
    CHECK(!strcmp(hdr->label, o->label), "the label is \"%s\"", hdr->label);
    CHECK(hdr->sector_size == o->sector_size && hdr->payload_offset == LUKS_NEW_DATA_OFFSET, "sectors of %u bytes, data at %llu",
          hdr->sector_size, (unsigned long long)hdr->payload_offset);

    r = luks_unlock(hdr, read_disk, d, (const uint8_t*)passphrase, strlen(passphrase), -1, found, &len, &slot);
    CHECK(r == LUKS_OK && len == LUKS_NEW_KEY_SIZE && slot == 0 && !memcmp(found, key, len), "unlocking: %d, %u bytes", r, len);

    r = luks_unlock(hdr, read_disk, d, (const uint8_t*)"wrong", 5, -1, found, &len, &slot);
    CHECK(r == LUKS_ERR_NOKEY, "unlocking with the wrong passphrase: %d", r);
    free(hdr);
}

// If it stops after any of the writes, there's either no container, or one that can be opened.
static void test_interrupted(disk* d, uint64_t size, const luks_new_options* o, const luks_new_device* dev) {
    uint8_t key[LUKS_MAX_KEY];

    for (long writes = 0;; writes++) {
        luks_header* hdr = calloc(1, sizeof(*hdr));
        char err[256];
        int r, found;

        d->left = writes;
        r = luks_create(o, size, (const uint8_t*)passphrase, strlen(passphrase), dev, key);
        found = luks_read_header(read_disk, d, size, hdr, err, sizeof(err));

        // the first write destroys the primary header, and the secondary one is 16 KiB after it
        if (writes > 0 && r != LUKS_OK)
            CHECK((found == LUKS_OK) == (d->last == 16384), "after %ld writes: %d, last at %llu", writes, found,
                  (unsigned long long)d->last);

        free(hdr);

        if (r == LUKS_OK)
            break;

        CHECK(r == LUKS_ERR_IO, "after %ld writes: %d", writes, r);
    }

    d->left = -1;
}

int main(int argc, char** argv) {
    luks_new_options o = { .label = "Backup", .digest_iterations = 1000 };
    uint8_t key[LUKS_MAX_KEY];
    disk d = { .left = -1 };
    const luks_new_device dev = { &d, write_disk, flush_disk, get_random };
    struct stat st;
    int r;

    if (argc != 4 || (d.fd = open(argv[1], O_RDWR)) < 0 || fstat(d.fd, &st))
        return 2;

    o.sector_size = (uint32_t)atoi(argv[2]);

    if (!strcmp(argv[3], "pbkdf2")) {
        o.kdf.type = LUKS_KDF_PBKDF2;
        o.kdf.hash = LUKS_HASH_SHA256;
        o.kdf.iterations = 1000;
    } else {
        o.kdf.type = LUKS_KDF_ARGON2ID;
        o.kdf.time = 4;
        o.kdf.memory = 8192;
        o.kdf.cpus = 4;
    }

    test_base64();

    if (o.kdf.type == LUKS_KDF_PBKDF2)
        test_interrupted(&d, (uint64_t)st.st_size, &o, &dev);

    r = luks_create(&o, LUKS_NEW_MIN_SIZE - 4096, (const uint8_t*)passphrase, strlen(passphrase), &dev, key);
    CHECK(r == LUKS_ERR_ARG, "creating a container that's too small: %d", r);

    r = luks_create(&o, (uint64_t)st.st_size, (const uint8_t*)passphrase, strlen(passphrase), &dev, key);
    CHECK(r == LUKS_OK, "creating a container: %d", r);
    check_container(&d, (uint64_t)st.st_size, &o, key);
    close(d.fd);

    return finish("luks_create");
}
