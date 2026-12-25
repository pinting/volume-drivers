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

#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

// The two ways to the folder: 0 is the local one, 1 the share's.
extern const wchar_t* dirs[2];
extern const char* const sides[2];

int run_coherent(uint64_t seed, DWORD seconds);
int run_notify(void);
int run_oplocks(wchar_t* path);
