// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Runs WinExt4's core on an image, for the tests on the host (tests/unit/ext4):
//   e4walk [OPTIONS] IMAGE walk           print a manifest of all files, sorted by path
//   e4walk [OPTIONS] IMAGE fuzz           read all directories and files, ignoring errors
//   e4walk [OPTIONS] IMAGE lookup PATH    print the inode number and type, or ENOENT
//   e4walk [OPTIONS] IMAGE cat PATH       print the contents of a file
//   e4walk [OPTIONS] IMAGE statfs         print information about the volume
//   e4walk -w [OPTIONS] IMAGE run SCRIPT|-    make changes using a script (see script.c)
//   e4walk -w [OPTIONS] IMAGE stress THREADS SECONDS SEED [shutdown]    (see stress.c)
// Options: -w mounts the image read-write, -s SECTOR sets the sector size, -v prints more, -q
// prints nothing.
// The fields of a line in the manifest are separated by tabs: path, type (f d l c b p s ?),
// permissions (octal), uid, gid, inode, size, crc32c of the contents (->target for symlinks,
// major,minor for devices), extended attributes (name=size:crc32c;...), mtime
// (seconds.nanoseconds), links.
// Exit codes: 0 success, 1 errors (for walk this means any error), 2 wrong usage, 3 mounting
// failed.

#define _GNU_SOURCE
#include <fcntl.h>
#include <stdarg.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#include "e4walk.h"

#define USAGE 2
#define NOT_MOUNTED 3

struct e4_fs* fs;
bool fuzzing;

static int errors;

void fail(const char* format, ...) {
    va_list arguments;

    errors++;

    if (fuzzing)
        return;

    va_start(arguments, format);
    fprintf(stderr, "e4walk: ");
    vfprintf(stderr, format, arguments);
    fputc('\n', stderr);
    va_end(arguments);
}

static int walk_all(void) {
    walk();

    if (!fuzzing)
        print_manifest();

    free_manifest();

    return errors && !fuzzing ? 1 : 0;
}

static int look_up(const char* path) {
    struct e4_inode* inode;
    struct e4_attr attributes;
    int err = resolve(path, &inode);

    if (err == E4_ERR_NOENT) {
        printf("ENOENT\n");

        return 0;
    }

    if (err) {
        printf("%s\n", e4_strerror(err));

        return 1;
    }

    e4_getattr(inode, &attributes);
    printf("%u %c\n", attributes.ino, get_type(attributes.mode));
    e4_iput(inode);

    return 0;
}

static int print_contents(const char* path) {
    static char data[1 << 20];
    struct e4_inode* inode;
    struct e4_attr attributes;
    size_t done;
    int err = resolve(path, &inode);

    if (err) {
        fprintf(stderr, "e4walk: %s: %s\n", path, e4_strerror(err));

        return 1;
    }

    e4_getattr(inode, &attributes);

    for (uint64_t offset = 0; offset < attributes.size; offset += done) {
        e4_ilock_shared(inode);

        err = e4_read(inode, offset, data, sizeof(data), &done);

        e4_iunlock(inode);

        if (err || !done) {
            e4_iput(inode);

            return 1;
        }

        fwrite(data, 1, done, stdout);
    }

    e4_iput(inode);

    return 0;
}

static int print_volume(void) {
    struct e4_statfs s;

    e4_statfs(fs, &s);

    printf("block_size %u\ncluster_size %u\n", s.block_size, s.cluster_size);

    printf("blocks %llu\nfree_blocks %llu\navail_blocks %llu\n", (unsigned long long)s.blocks,
           (unsigned long long)s.free_blocks, (unsigned long long)s.avail_blocks);

    printf("inodes %llu\nfree_inodes %llu\n", (unsigned long long)s.inodes, (unsigned long long)s.free_inodes);
    printf("label %s\nreadonly %d\ncasefold %d\n", s.label, s.readonly, s.casefold);

    return 0;
}

static int run_command(int argc, char** argv) {
    const char* command = argv[0];

    if (fuzzing || !strcmp(command, "walk"))
        return walk_all();

    if (!strcmp(command, "lookup") && argc >= 2)
        return look_up(argv[1]);

    if (!strcmp(command, "cat") && argc >= 2)
        return print_contents(argv[1]);

    if (!strcmp(command, "statfs"))
        return print_volume();

    if (!strcmp(command, "run") && argc >= 2)
        return run_script(argv[1]);

    if (!strcmp(command, "stress") && argc >= 4)
        return stress((unsigned)atoi(argv[1]), (unsigned)atoi(argv[2]), (unsigned)atoi(argv[3]), argc >= 5);

    fprintf(stderr, "e4walk: unknown command %s\n", command);

    return USAGE;
}

static int mount(struct e4h_dev* device, const char* command) {
    struct e4_mount_opts options = { .readonly = device->readonly };
    struct stat st;
    char why[128];
    int err;

    fstat(device->fd, &st);

    err = e4_mount(device, (uint64_t)st.st_size, device->sector, &options, &fs, why, sizeof(why));

    if (err) {
        if (!fuzzing)
            fprintf(stderr, "e4walk: mount: %s (%s)\n", e4_strerror(err), why);

        return NOT_MOUNTED;
    }

    if (strcmp(command, "run") || !e4_readonly(fs))
        return 0;

    fprintf(stderr, "e4walk: mounted read-only: %s\n", why);
    e4_unmount(fs);

    return NOT_MOUNTED;
}

static int unmount(int code) {
    int err = e4_unmount(fs);

    if (fuzzing)
        return code;

    if (err)
        fprintf(stderr, "e4walk: unmount: %s\n", e4_strerror(err));

    if (e4h_corruptions)
        fprintf(stderr, "e4walk: %ld corruptions reported\n", e4h_corruptions);

    if (!code && (err || e4h_corruptions))
        return 1;

    return code;
}

static bool parse_options(int argc, char** argv, struct e4h_dev* device) {
    int option;

    while ((option = getopt(argc, argv, "s:vqw")) != -1) {
        switch (option) {
            case 'w':
                device->readonly = false;
                break;
            case 's':
                device->sector = (uint32_t)atoi(optarg);
                break;
            case 'v':
                e4h_log_level = 3;
                break;
            case 'q':
                e4h_log_level = -1;
                break;
            default:
                return false;
        }
    }

    return argc - optind >= 2;
}

int main(int argc, char** argv) {
    struct e4h_dev device = { .sector = 512, .readonly = true };
    const char* image;
    int code;

    if (!parse_options(argc, argv, &device)) {
        fprintf(stderr, "usage: see tests/unit/ext4/host/e4walk.c\n");

        return USAGE;
    }

    image = argv[optind];
    argc -= optind + 1;
    argv += optind + 1;

    if (!strcmp(argv[0], "fuzz")) {
        fuzzing = true;
        e4h_log_level = -1;
    }

    device.fd = open(image, device.readonly ? O_RDONLY : O_RDWR);

    if (device.fd < 0) {
        perror(image);

        return USAGE;
    }

    code = mount(&device, argv[0]);

    if (!code)
        code = unmount(run_command(argc, argv));
    else if (fuzzing)
        code = 0;

    close(device.fd);

    return code;
}
