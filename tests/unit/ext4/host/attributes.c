// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Functions for extended attributes.

#define _GNU_SOURCE
#include <stdlib.h>
#include <string.h>

#include "e4_crc.h"
#include "e4walk.h"

typedef struct {
    struct e4_inode* inode;
    char* texts[512];
    int count;
} attribute_list;

static const char* get_prefix(int index) {
    switch (index) {
        case E4_XATTR_INDEX_USER:
            return "user.";
        case E4_XATTR_INDEX_POSIX_ACL_ACCESS:
            return "system.posix_acl_access";
        case E4_XATTR_INDEX_POSIX_ACL_DEFAULT:
            return "system.posix_acl_default";
        case E4_XATTR_INDEX_TRUSTED:
            return "trusted.";
        case E4_XATTR_INDEX_SECURITY:
            return "security.";
        case E4_XATTR_INDEX_SYSTEM:
            return "system.";
        case E4_XATTR_INDEX_RICHACL:
            return "system.richacl";
        case E4_XATTR_INDEX_ENCRYPTION:
            return "encryption.";
        default:
            return "unknown.";
    }
}

static int add_attribute(void* context, int index, const char* name, unsigned length, uint32_t size) {
    attribute_list* list = context;
    char* value = malloc(size + 1);
    char* text;
    size_t done;
    int err = e4_xattr_get(list->inode, index, name, length, value, size, &done);

    if (err || done != size)
        fail("xattr %s%.*s of inode %u: %s", get_prefix(index), (int)length, name, e4_ino(list->inode),
             e4_strerror(err));
    else if (index == E4_XATTR_INDEX_SYSTEM && length == 4 && !memcmp(name, "data", 4)) {
        // "system.data" is inline data rather than an attribute that's visible to users
    } else if (list->count < (int)COUNT(list->texts) &&
               asprintf(&text, "%s%.*s=%u:%08x", get_prefix(index), (int)length, name, size,
                        ~e4_crc32c(~0u, value, size)) > 0)
        list->texts[list->count++] = text;

    free(value);

    return 0;
}

static int compare_texts(const void* a, const void* b) {
    return strcmp(*(char* const*)a, *(char* const*)b);
}

// Writes NAME=size:crc;... in alphabetical order, or "-" if there aren't any.
void describe_attributes(struct e4_inode* inode, const char* path, char* out, size_t size) {
    attribute_list list = { .inode = inode };
    size_t used = 0;
    int err;

    e4_ilock_shared(inode);

    err = e4_xattr_list(inode, add_attribute, &list);

    e4_iunlock(inode);

    if (err)
        fail("%s: xattr list: %s", path, e4_strerror(err));

    strcpy(out, "-");

    if (list.count)
        qsort(list.texts, list.count, sizeof(char*), compare_texts);

    for (int i = 0; i < list.count; i++) {
        if (used + strlen(list.texts[i]) + 2 < size)
            used += (size_t)sprintf(out + used, "%s%s", i ? ";" : "", list.texts[i]);

        free(list.texts[i]);
    }
}
