// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>

#include "e4.h"
#include "ondisk.h"
#include "os_host.h"

#define COUNT(array) (sizeof(array) / sizeof((array)[0]))

typedef struct {
    char name[256];
    unsigned length;
    uint32_t ino;
    unsigned type;
} entry;

typedef struct {
    entry* entries;
    size_t count;
    size_t capacity;
    uint64_t next; // cookie for the next call
    size_t limit; // maximum number of entries per call, or 0 for no limit
    size_t added; // number of entries added by this call
} listing;

// e4walk.c
extern struct e4_fs* fs;
extern bool fuzzing;

void fail(const char* format, ...); // increases the error count, and prints the message unless we're fuzzing

// paths.c
char get_type(uint16_t mode);
int resolve(const char* path, struct e4_inode** out);
int resolve_parent(const char* path, struct e4_inode** folder, const char** name);
int read_entries(struct e4_inode* folder, uint64_t cookie, listing* l);
int compare_entries(const void* a, const void* b);

// contents.c
void describe_contents(struct e4_inode* inode, uint64_t size, char* out);

// attributes.c
void describe_attributes(struct e4_inode* inode, const char* path, char* out, size_t size);

// walk.c
void walk(void); // checks all files, comparing all possible ways of reading them
void print_manifest(void);
void free_manifest(void);

// operations.c
int run_operation(char** words, int count);
void release_all(void);

// script.c
int run_script(const char* path);

// stress.c
int stress(unsigned threads, unsigned seconds, unsigned seed, bool shutdown);
