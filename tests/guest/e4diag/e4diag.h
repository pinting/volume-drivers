// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#include <windows.h>
#include <winioctl.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "../../../ext4/src/include/winext4_ioctl.h"

#define OTHER_ERROR 3 // exit code

// main.c
HANDLE open_driver(void);
bool query_stats(HANDLE driver, winext4_stats* stats);

// perf.c
int measure_command(void);

// volumes.c
int list_volumes(void);

// walk.c
int walk(const wchar_t* root);

// names.c
size_t convert_name(const wchar_t* name, size_t length, char* out); // out: 4 bytes for each character and a 0
void read_link_target(HANDLE h, char* out, size_t size);

// contents.c
void describe_contents(const wchar_t* path, char* out, size_t size);
void describe_attributes(HANDLE h, char* out, size_t size);
