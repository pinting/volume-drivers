// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Formats an image with mkext4's code: e4format IMAGE LABEL SECONDS [ea_inode] [failing write]. The size is that of the
// image, which has to exist already. Fails if anything is written twice in a way that depends on the order, or outside of
// the image.

#define _FILE_OFFSET_BITS 64
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#include "format/format.h"

typedef struct {
    int fd;
    uint64_t size, written;
    long left; // writes until one fails, or -1
} image;

static int write_image(void* ctx, uint64_t offset, const void* data, size_t len) {
    image* im = ctx;

    if (offset % 4096 || len % 4096 || len == 0 || offset + len > im->size) {
        fprintf(stderr, "write of %zu bytes at %llu\n", len, (unsigned long long)offset);
        abort();
    }

    if (im->left >= 0 && im->left-- == 0)
        return -1;

    im->written += len;

    return pwrite(im->fd, data, len, (off_t)offset) != (ssize_t)len;
}

static int flush_image(void* ctx) {
    (void)ctx;

    return 0;
}

int main(int argc, char** argv) {
    e4_format_options options = { 0 };
    e4_format_result result = { 0 };
    image im = { .left = -1 };
    e4_format_device device = { &im, write_image, flush_image };
    struct stat st;
    int r;

    if (argc < 4 || (im.fd = open(argv[1], O_RDWR)) < 0 || fstat(im.fd, &st))
        return 2;

    im.size = options.size = (uint64_t)st.st_size;
    strncpy(options.label, argv[2], sizeof(options.label));
    options.now = atoll(argv[3]);
    options.ea_inode = argc > 4 && !strcmp(argv[4], "ea_inode");
    if (argc > 5)
        im.left = atol(argv[5]);

    for (int i = 0; i < 16; i++) {
        options.uuid[i] = (uint8_t)(i * 37 + options.now);
        options.hash_seed[i] = (uint8_t)(i * 91 + 5);
    }

    options.uuid[6] = (options.uuid[6] & 0x0F) | 0x40;
    options.uuid[8] = (options.uuid[8] & 0x3F) | 0x80;

    r = e4_format(&options, &device, &result);
    printf("FORMAT r=%d blocks=%llu free=%llu journal=%llu inodes=%u written=%llu\n", r, (unsigned long long)result.blocks,
           (unsigned long long)result.free_blocks, (unsigned long long)result.journal_blocks, result.inodes,
           (unsigned long long)im.written);
    close(im.fd);

    return r ? 1 : 0;
}
