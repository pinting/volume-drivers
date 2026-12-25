// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winioctl.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "../rng.h"

#ifndef DEVICE_DSM_FLAG_TRIM_BYPASS_RZAT
#define DEVICE_DSM_FLAG_TRIM_BYPASS_RZAT 0x40000000
#endif

#define UNIT 512 // the content of each is a function of the seed, its number and its generation
#define TRIMMED 0xffffffffu // a generation: the content is undefined
#define MIB (1u << 20)
#define USAGE 64 // exit code

typedef struct {
    uint64_t start; // sector
    uint32_t count; // sectors
} extent;

typedef struct {
    HANDLE handle;
    uint64_t size;
    uint64_t units;
    uint64_t sectors;
    DWORD sector_size;
    DWORD sector_units; // in a sector
} disk;

typedef struct {
    const wchar_t* path;
    uint32_t epochs;
    LONG writes; // of an epoch, at most
    int threads;
    uint32_t max_sectors;
    LONG trims;
    const wchar_t* log; // "-": none
    const wchar_t* map; // "-": none
    bool verify_start;
    bool verify_end;
    bool flush;
    bool fresh;
} run_options;

// main.c
extern uint64_t seed;

void* allocate(size_t size); // pages of zeros
void* allocate_array(uint64_t count, size_t size); // zeros
HANDLE create_event(bool manual);
void die(const char* what); // with the last error
void report(const char* format, ...);
void fail(const char* format, ...); // counts it, and prints the first ones
void count_failure(void);
LONG get_failures(void);
int finish(void); // prints the result and returns the exit code

// device.c
extern disk device;

void open_device(const wchar_t* path);
bool try_io(bool write, uint64_t offset, void* data, DWORD size, HANDLE event, DWORD* error);
bool do_io(bool write, uint64_t offset, void* data, DWORD size, HANDLE event); // an error is a failure
void flush_device(void);
bool trim_range(HANDLE h, uint64_t offset, uint64_t length, DWORD flags);
int trim(const wchar_t* path, uint64_t offset, uint64_t length, DWORD flags);
int hold(const wchar_t* path, DWORD seconds, bool read_only);

// content.c
extern uint32_t* generations; // of each unit (the model, as of the last completed epoch)

void create_model(uint32_t generation);
void set_generation(const extent* sectors, uint32_t generation);
void fill_units(uint8_t* data, uint64_t first, uint64_t count, uint64_t generation);
void check_units(const uint8_t* data, uint64_t first, uint64_t count, uint32_t newest, const char* when);
void verify_device(uint32_t newest, const char* when);

// map.c
void write_map(const wchar_t* path);
void read_map(const wchar_t* path);
uint32_t find_newest(void);

// schedule.c
typedef struct {
    extent* writes;
    extent* trims;
    LONG write_count;
    LONG trim_count;
    uint8_t* busy; // per sector: touched by this epoch
} schedule;

void create_schedule(schedule* s, const run_options* options);
void plan_epoch(schedule* s, uint32_t epoch, const run_options* options);
bool is_busy(const schedule* s, extent sectors);
extent choose_extent(rng_t* random, uint32_t max_sectors);

// run.c, edge.c, region.c, bench.c
int run(const run_options* options);
int check_edges(const wchar_t* path);
int use_region(const wchar_t* path, uint64_t generation, bool write, uint64_t offset, uint64_t length);
int measure(const wchar_t* path, uint64_t mib, DWORD kib, int depth, bool random);
