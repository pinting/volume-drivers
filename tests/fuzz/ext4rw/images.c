// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

// Loading and damaging the seed images.

#include <dirent.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "ext4rw.h"

#define IMAGES_MAX 64

typedef struct {
    uint8_t* data;
    size_t size;
    uint32_t* words; // offsets of the words in its metadata
    unsigned word_count;
} seed_image;

static seed_image images[IMAGES_MAX];
static unsigned image_count;

static int compare_names(const struct dirent** a, const struct dirent** b) {
    return strcmp((*a)->d_name, (*b)->d_name);
}

static uint32_t read_word(const uint8_t* p) {
    uint32_t word;

    memcpy(&word, p, sizeof(word));

    return word;
}

// Finds the words that aren't zero or are next to one that isn't. This leaves out the long runs of
// 0xFF in bitmaps.
static void find_words(seed_image* image) {
    image->words = malloc(image->size + 16);

    for (size_t offset = 0; offset + 12 <= image->size; offset += 4) {
        const uint8_t* around = image->data + (offset ? offset - 4 : 0);
        uint32_t a = read_word(around), b = read_word(around + 4), c = read_word(around + 8);

        if ((a | b | c) && (a & b & c) != ~0u)
            image->words[image->word_count++] = (uint32_t)offset;
    }
}

static void load_image(const char* path) {
    seed_image* image = &images[image_count++];
    FILE* file = fopen(path, "rb");

    if (!file) {
        perror(path);
        exit(2);
    }

    fseek(file, 0, SEEK_END);

    image->size = (size_t)ftell(file);

    rewind(file);

    image->data = malloc(image->size);

    if (fread(image->data, 1, image->size, file) != image->size) {
        perror(path);
        exit(2);
    }

    fclose(file);
    find_words(image);
}

size_t load_images(const char* folder) {
    struct dirent** list;
    size_t largest = 0;
    int count = scandir(folder, &list, NULL, compare_names);

    for (int i = 0; i < count; i++) {
        const char* suffix = strrchr(list[i]->d_name, '.');
        char path[4096];

        if (suffix && !strcmp(suffix, ".img") && image_count < IMAGES_MAX) {
            snprintf(path, sizeof(path), "%s/%s", folder, list[i]->d_name);
            load_image(path);
        }

        free(list[i]);
    }

    if (!image_count) {
        fprintf(stderr, "%s has no images\n", folder);
        exit(2);
    }

    free(list);

    for (unsigned i = 0; i < image_count; i++)
        if (images[i].size > largest)
            largest = images[i].size;

    return largest;
}

size_t copy_image(unsigned number, uint8_t* out) {
    const seed_image* image = &images[number % image_count];

    memcpy(out, image->data, image->size);

    return image->size;
}

// Changes up to 4 bytes. The input contains the location (2 bytes), the type of change (1 byte) and
// a value (4 bytes).
void patch_image(unsigned number, uint8_t* out, const uint8_t* input) {
    static const uint32_t odd[] = {
        0, 1, 0xFFFFFFFF, 0x7FFFFFFF, 0x80000000, 0xFFFF, 0x8000, 0x7FFF, 0xFF, 0x80, 2, 8, 11, 0x10000, 1024, 4096,
    };
    const seed_image* image = &images[number % image_count];
    unsigned where = input[0] | input[1] << 8, how = input[2];
    uint32_t value = read_word(input + 3), offset;
    unsigned size = 1u << (how & 3);

    // one in 8 patches goes to the superblock, and one in 16 to the first group descriptors
    if (where < 0x2000)
        offset = 1024 + where % 1024;
    else if (where < 0x3000)
        offset = 2048 + where % 2048;
    else
        offset = image->words[(where * 7919u + (how >> 5) * 65537u) % image->word_count] + (how >> 3 & 3);

    if (how & 4)
        value = odd[value % COUNT(odd)];

    // copy a word from somewhere else
    if (size == 8) {
        size = 4;
        value = read_word(out + image->words[value % image->word_count]);
    }

    if (offset + size <= image->size)
        memcpy(out + offset, &value, size);
}
