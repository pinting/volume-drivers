// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// A libFuzzer target for writing to damaged filesystems with WinExt4's core. It picks one of the
// seed images ($E4_SEEDS, created by mkfs.ext4 and e4walk) and changes some of the words in its
// metadata. It then mounts the image read-write, and performs a list of operations on it in the
// same way as the driver would. fuzz_ext4 also tests damaged images, but is read-only.
//
// The input consists of the image, the flags, the number of patches (one byte each), the patches
// (see images.c) and the operations (see operations.c). The checks in csum.c are disabled for this
// build, see run_fuzz.sh.

#include <stdio.h>
#include <stdlib.h>

#include "e4_crc.h"
#include "ext4rw.h"
#include "os_host.h"

#define FLAG_BIG_SECTORS 1
#define FLAG_NO_DISCARD 2
#define FLAG_SHUTDOWN 4 // when it's finished
#define FLAG_FAIL_OFTEN 0x20
#define FLAG_FAIL_MOUNT 0x40 // also for the allocations while mounting
#define FLAG_FAIL_ALLOCATIONS 0x80 // make random allocations fail

#define HEADER_SIZE 3
#define PATCH_SIZE 7
#define PATCHES_MAX 24
#define OPERATIONS_MAX 64

struct e4_fs* fs;

static uint8_t* image;

int LLVMFuzzerInitialize(int* argc, char*** argv) {
    const char* folder = getenv("E4_SEEDS");

    if (!folder) {
        fprintf(stderr, "E4_SEEDS isn't set\n");
        exit(2);
    }

    image = malloc(load_images(folder));

    e4_crc_init();

    e4h_log_level = -1;
    e4h_no_sleep = true;

    return 0;
}

// We can't repair every feature of what's being mounted, but we can fix the superblock's checksum.
static void repair_superblock(void) {
    struct e4_super* super = (struct e4_super*)(image + 1024);

    super->s_checksum = e4_crc32c(~0u, super, offsetof(struct e4_super, s_checksum));
}

static bool mount(struct e4h_dev* device, unsigned flags) {
    struct e4_mount_opts options = { .cache_mb = 2, .nodiscard = flags & FLAG_NO_DISCARD };
    bool failing = (flags & FLAG_FAIL_ALLOCATIONS) && (flags & FLAG_FAIL_MOUNT);
    int err;

    e4h_fail_seed = flags;
    e4h_fail_alloc = failing ? 64 : 0;

    err = e4_mount(device, device->mem_len, device->sector, &options, &fs, NULL, 0);

    e4h_fail_alloc = 0;

    return !err;
}

static void use(const uint8_t* input, const uint8_t* end, unsigned flags) {
    if (flags & FLAG_FAIL_ALLOCATIONS)
        e4h_fail_alloc = flags & FLAG_FAIL_OFTEN ? 16 : 64;

    if (open_root())
        for (int i = 0; i < OPERATIONS_MAX && end - input >= OPERATION_SIZE; i++, input += OPERATION_SIZE)
            run_operation(input);

    if (flags & FLAG_SHUTDOWN)
        e4_shutdown(fs);

    close_all();
    e4_unmount(fs);

    e4h_fail_alloc = 0;
}

int LLVMFuzzerTestOneInput(const uint8_t* data, size_t size) {
    const uint8_t* input = data + HEADER_SIZE;
    const uint8_t* end = data + size;
    struct e4h_dev device = { .fd = -1, .wmem = image };
    unsigned number, flags;

    if (size < HEADER_SIZE)
        return 0;

    number = data[0];
    flags = data[1];
    device.sector = flags & FLAG_BIG_SECTORS ? 4096 : 512;
    device.mem_len = copy_image(number, image);

    for (int i = data[2] % PATCHES_MAX; i && end - input >= PATCH_SIZE; i--, input += PATCH_SIZE)
        patch_image(number, image, input);

    repair_superblock();

    if (mount(&device, flags))
        use(input, end, flags);

    return 0;
}
