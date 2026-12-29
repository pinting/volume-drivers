// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdarg.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define MAX_FILES 4000
#define BUFFER (1u << 20)
#define ALIGN 4096u
#define MIB(bytes) ((unsigned long long)(bytes) >> 20)

typedef enum { CACHED, UNBUFFERED, PREALLOCATED, MAPPED, KIND_COUNT } file_kind;

typedef struct {
    uint64_t id, size;
    file_kind kind;
} file;

// A thread and its files.
typedef struct {
    int number;
    uint64_t random, written;
    file files[MAX_FILES];
    int count;
    uint8_t *buf, *back;
} writer;

// main.c
extern const wchar_t* directory;
extern volatile LONG failed;

void fail(const char* format, ...); // prints FULL_BAD and the text, and carries on
bool is_disk_full(DWORD error);
uint64_t round_up(uint64_t size); // rounds up to whole pages
// the contents only depend on the file and the offset
void make_content(uint8_t* p, uint64_t id, uint64_t offset, size_t size);

// files.c: the threads
void init_writer(writer* w, int number, uint64_t seed);
DWORD WINAPI fill_disk(void* w);
DWORD WINAPI check_files(void* w);
DWORD WINAPI check_and_delete(void* w);

// own.c: the file that has been allocated in advance
void create_own(void);
void write_own(uint8_t* buf, int round, int rounds);
void check_own(uint8_t* want, uint8_t* got);
