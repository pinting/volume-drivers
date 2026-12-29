// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Counts the allocations for each pool tag before and after many requests of the same type.

#include "pool.h"

#define POOL_TAG_INFORMATION 22
#define LENGTH_MISMATCH ((NTSTATUS)0xC0000004) // STATUS_INFO_LENGTH_MISMATCH
#define TAG_SIZE 4

typedef struct {
    char tag[TAG_SIZE];
    ULONG paged_allocs;
    ULONG paged_frees;
    SIZE_T paged_used;
    ULONG nonpaged_allocs;
    ULONG nonpaged_frees;
    SIZE_T nonpaged_used;
} pool_tag;

typedef struct {
    ULONG count;
    pool_tag tags[];
} pool_tags;

typedef struct {
    char tag[TAG_SIZE + 1]; // empty for none
    LONG allocations;
    LONG64 bytes;
} growth;

static pool_tags* take_snapshot(void) {
    ULONG size = 1 << 20, needed;
    pool_tags* tags = malloc(size);

    while (NtQuerySystemInformation((SYSTEM_INFORMATION_CLASS)POOL_TAG_INFORMATION, tags, size, &needed) ==
           LENGTH_MISMATCH) {
        size *= 2;
        tags = realloc(tags, size);
    }

    return tags;
}

static LONG count_alive(const pool_tag* tag) {
    return (LONG)(tag->paged_allocs - tag->paged_frees + tag->nonpaged_allocs - tag->nonpaged_frees);
}

static LONG64 count_bytes(const pool_tag* tag) {
    return (LONG64)(tag->paged_used + tag->nonpaged_used);
}

static const pool_tag* find_tag(const pool_tags* tags, const char* name) {
    static const pool_tag none;

    for (ULONG i = 0; i < tags->count; i++)
        if (!memcmp(tags->tags[i].tag, name, TAG_SIZE))
            return &tags->tags[i];

    return &none;
}

// Returns the tag that has grown the most, if this is at least the limit. If only isn't empty, just
// checks this tag.
static growth find_growth(const pool_tags* before, const pool_tags* after, const char* only, LONG limit) {
    growth worst = { .allocations = limit - 1 };

    for (ULONG i = 0; i < after->count; i++) {
        const pool_tag* now = &after->tags[i];
        const pool_tag* then = find_tag(before, now->tag);
        LONG allocations = count_alive(now) - count_alive(then);

        // used by Windows' memory manager, and also grows with NTFS
        if (!memcmp(now->tag, "MPte", TAG_SIZE))
            continue;

        if ((only[0] && memcmp(now->tag, only, TAG_SIZE)) || allocations <= worst.allocations)
            continue;

        memcpy(worst.tag, now->tag, TAG_SIZE);

        worst.allocations = allocations;
        worst.bytes = count_bytes(now) - count_bytes(then);
    }

    return worst;
}

static void settle(void) {
    HANDLE v = CreateFileW(volume, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    FlushFileBuffers(v);
    close(v);
}

// Does the request many times. Returns the tag that has grown, after waiting a while for anything
// that gets freed later.
static growth measure(request_fn run, int times, const char* only) {
    pool_tags* before;
    growth grown;

    settle();

    before = take_snapshot();

    for (int i = 0; i < times; i++)
        run(i);

    for (int wait = 0; wait < 9; wait++) {
        pool_tags* after;

        // Settling keeps the volume busy. So the last time leave it alone for longer, as WinExt4 keeps
        // changed blocks in memory until it has been idle for 5 seconds.
        if (wait > 0)
            Sleep(wait == 8 ? 12000 : 1000);

        settle();

        after = take_snapshot();
        grown = find_growth(before, after, only, times * 9 / 10);

        free(after);

        if (!grown.tag[0])
            break;
    }

    free(before);

    return grown;
}

void check_leak(const char* name, request_fn run, int times) {
    growth grown = { 0 };

    // anything needed by the first requests stays allocated
    for (int i = 0; i < 20; i++)
        run(i);

    for (int round = 0; round < 3; round++) {
        grown = measure(run, times, grown.tag);

        if (!grown.tag[0])
            return;
    }

    printf("LEAK %s: %.4s %ld in %d, %lld bytes\n", name, grown.tag, grown.allocations, times, grown.bytes);
    fflush(stdout);
}
