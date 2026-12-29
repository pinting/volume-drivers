// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Common functions for the test programs that run on the host.

#pragma once

#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

#define COUNT(array) (sizeof(array) / sizeof((array)[0]))

#define CHECK(condition, ...)                                 \
    do {                                                      \
        checks++;                                             \
                                                              \
        if (!(condition)) {                                   \
            failures++;                                       \
            fprintf(stderr, "FAIL %s:%d: ", __FILE__, __LINE__); \
            fprintf(stderr, __VA_ARGS__);                     \
            fprintf(stderr, "\n");                            \
        }                                                     \
    } while (0)

static int checks;
static int failures;

static inline size_t parse_hex(const char* text, uint8_t* out, size_t max) {
    size_t size = 0;

    while (size < max && sscanf(text + 2 * size, "%2hhx", &out[size]) == 1)
        size++;

    return size;
}

// Prints the result and returns the exit code.
static inline int finish(const char* what) {
    printf("%s: %d checks, %d failures\n", what, checks, failures);

    return failures ? 1 : 0;
}
