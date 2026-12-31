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

#define MAX_THREADS 32
#define MAX_FAILURES 20 // stop after this many
#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

// main.c
extern const wchar_t* directory;
extern int thread_count;
extern volatile bool done; // set when the threads should end
extern volatile LONG failures;

void fail(const char* format, ...); // prints FAIL and the text, and carries on
void run_threads(LPTHREAD_START_ROUTINE run, DWORD milliseconds); // each thread gets its number as the argument
void make_path(wchar_t* path, const wchar_t* name);

void race_rounds(DWORD abilities, DWORD milliseconds);
void churn(DWORD milliseconds);
void check_written(DWORD milliseconds);
void check_names(DWORD milliseconds);
void check_deleted(DWORD milliseconds);
void check_mapped(bool can_wait);
void check_listed(DWORD milliseconds);
void check_junctions(DWORD milliseconds);
