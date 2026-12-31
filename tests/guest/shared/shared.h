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
#define MAX_THREADS 32

// common.c
void die(const char* what); // prints FAIL, what failed and the Windows error, and ends the program
uint32_t next_random(uint64_t* state);
uint64_t mix(uint64_t n);
void read_exactly(HANDLE h, uint64_t offset, void* buf, uint32_t size, const char* what);
void write_exactly(HANDLE h, uint64_t offset, const void* buf, uint32_t size, const char* what);
void set_size(HANDLE h, uint64_t size);

// The commands, which are described in main.c. argv[0] is the first argument of the command.
int run_records(int argc, wchar_t** argv);
int run_sqlite(int argc, wchar_t** argv);
int run_sqlite_ack(int argc, wchar_t** argv);
int run_sqlite_check(int argc, wchar_t** argv);
int run_sqlite_worker(int argc, wchar_t** argv);
int run_mapped(int argc, wchar_t** argv);
int run_pages(int argc, wchar_t** argv);
int run_slow(int argc, wchar_t** argv);
int run_readers(int argc, wchar_t** argv);
int run_overtake(int argc, wchar_t** argv);
int run_direct(int argc, wchar_t** argv);
