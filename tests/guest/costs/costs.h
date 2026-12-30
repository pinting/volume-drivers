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

#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)
#define MIB (1u << 20)

// main.c
extern char data[MIB]; // random contents for files
double get_ms(void);
uint32_t next_random(void);
void fail(const char* what); // prints the last error and ends the program
HANDLE open_file(const char* path, DWORD access, DWORD disposition, DWORD flags);
void write_all(HANDLE h, const void* buf, DWORD size);
void write_at(HANDLE h, uint64_t offset, const void* buf, DWORD size);
void flush_file(HANDLE h);
void create_file(const char* path, DWORD size, bool flush);
void delete_file(const char* path);
void flush_volume(const char* dir, const char* name); // makes the filesystem commit, and prints how long this took

// The commands, which are described in main.c.
void run_files(const char* dir, int count);
void run_fragmented(const char* dir, int mb);
void make_directory(const char* dir, int count);
void use_directory(const char* dir, int count);
void prepare_overwrite(const char* dir);
void run_overwrite(const char* dir, int count, bool flush);
void prepare_forced(const char* dir);
void run_forced(const char* dir, int count, const char* kind);
void overwrite_ring(const char* path, uint32_t blocks, int count, bool through, bool flush); // ring.c
void run_wear(const char* dir, int count, const char* kind);
void print_bases(void);
