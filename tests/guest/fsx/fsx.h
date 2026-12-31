// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winioctl.h>
#include <winternl.h>
#include <tlhelp32.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

// common.c: any failure prints a line starting with FAIL and ends the program
extern void (*on_failure)(void); // if set, this gets called first
void die(const char* what);
void make_bytes(uint64_t seed, uint64_t stream, uint8_t* out, size_t len);
uint64_t make_number(uint64_t seed, uint64_t stream);
void write_all(HANDLE h, const uint8_t* buf, size_t len, const char* what);
void write_at(HANDLE h, uint64_t off, const uint8_t* buf, size_t len, const char* what);
size_t read_at(HANDLE h, uint64_t off, uint8_t* buf, size_t len, const char* what);
void set_size(HANDLE h, uint64_t size, const char* what);
uint64_t get_size(HANDLE h);
void enable_privilege(const wchar_t* name);

// The commands, which are described in main.c. argv[0] is the first argument of the command.
int run_fsx(int argc, wchar_t** argv);
int run_fsx_ntfs(int argc, wchar_t** argv);
int run_fsx_cuts(int argc, wchar_t** argv);
int run_fsx_unmapped(int argc, wchar_t** argv);
int run_journal(int argc, wchar_t** argv);
int run_through(int argc, wchar_t** argv);
int run_fill(int argc, wchar_t** argv);
int run_verifyfill(int argc, wchar_t** argv);
int run_pagefile(int argc, wchar_t** argv);
int run_append(int argc, wchar_t** argv);
int run_tail(int argc, wchar_t** argv);
int run_hog(int argc, wchar_t** argv);
int run_handles(int argc, wchar_t** argv);
