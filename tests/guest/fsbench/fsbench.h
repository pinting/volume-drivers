// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define LARGE_SIZE (384ull << 20)

// Windows makes writers wait once there are about 384 MiB of dirty pages in the test VM. The first size is well below
// that, and the second one is well above it.
#define BUFFERED_SIZE (256ull << 20)
#define BUFFERED_HUGE_SIZE (1024ull << 20)

#define LARGE_BLOCK (1u << 20) // for sequential I/O
#define SMALL_COUNT 2000
#define SMALL_SIZE 4096u

typedef struct {
    DWORD block;
    int depth; // queue depth
    uint64_t requests;
    bool write;
    bool random; // random offsets rather than sequential ones
} direct_load;

// main.c
double get_seconds(void);
void fail(const char* what); // ends the program
uint64_t next_random(uint64_t* state);
void fill_pattern(void* data, size_t size, uint64_t seed);

// direct.c
void create_large(const wchar_t* path);
double run_direct(const wchar_t* path, const direct_load* load, uint64_t seed);
void check_stamps(const wchar_t* path);

// buffered.c
extern double buffered_parts[3];
extern char buffered_waits[200];
double write_buffered(const wchar_t* path, uint64_t size);
double read_buffered(const wchar_t* path);

// small.c: each of these returns the number of operations
int create_small(const wchar_t* dir);
int list_small(const wchar_t* dir);
int query_small(const wchar_t* dir);
int read_small(const wchar_t* dir);
int rename_small(const wchar_t* dir);
int rename_small_and_back(const wchar_t* dir);
int delete_small(const wchar_t* dir, const wchar_t* prefix);
