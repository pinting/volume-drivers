// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>

#define OLD_SIZE 200000u // size of the initial files
#define BUFFER_SIZE (1u << 20) // size of the largest file

typedef enum { NOT_DONE, DONE, DAMAGED } state;

typedef struct {
    const wchar_t* name;
    void (*make)(void);
    state (*look)(void);
} change;

// changes.c
extern const change changes[];
extern const size_t change_count;

// files.c
void set_folder(const wchar_t* path);
const wchar_t* get_path(const wchar_t* name); // the result stays valid for the next three calls
void fail(const char* what); // prints the last error
HANDLE open_file(const wchar_t* name, DWORD access, DWORD disposition, DWORD flags);
void write_version(HANDLE h, const wchar_t* name, int version, uint32_t offset, uint32_t size);
bool exists(const wchar_t* name);
bool holds(const wchar_t* path, const wchar_t* name, int version, uint32_t size, uint32_t from, uint32_t to);
