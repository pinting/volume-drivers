// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winioctl.h>
#include <winternl.h>
#include <stdarg.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define PATH_SIZE 1024
#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

// of FILE_INFORMATION_CLASS, which winternl.h doesn't have in full
#define INFO_BASIC 4
#define INFO_DISPOSITION_EX 64
#define INFO_CASE_SENSITIVE 71

NTSTATUS NTAPI NtQueryInformationFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, FILE_INFORMATION_CLASS);
NTSTATUS NTAPI NtSetInformationFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, FILE_INFORMATION_CLASS);
NTSTATUS NTAPI NtQueryEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, BOOLEAN, PVOID, ULONG, PULONG, BOOLEAN);
NTSTATUS NTAPI NtSetEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG);

// common.c: everything that fails ends the program, with a line that begins with FAIL
void fail(const char* format, ...);
void die(const char* what);
void check(NTSTATUS status, const char* what);
const wchar_t* join(wchar_t* path, const wchar_t* dir, const wchar_t* name);
HANDLE open_file(const wchar_t* path, DWORD access, DWORD share, DWORD disposition, DWORD flags);
void write_at(HANDLE h, uint64_t offset, const void* buf, DWORD len, const char* what);
void read_at(HANDLE h, uint64_t offset, void* buf, DWORD len, const char* what);
void write_text(const wchar_t* path, const char* text, DWORD flags);
void expect_text(const wchar_t* path, const char* want, DWORD flags);
void expect_at(HANDLE h, uint64_t offset, const void* want, DWORD len, const char* what);
uint64_t draw(uint64_t* state);
void fill_pattern(uint8_t* buf, size_t len, uint64_t seed);

// xattrs.c
void set_ea(HANDLE h, const char* name, const void* value, USHORT len);

// the commands (main.c lists them); argv begins with a command's first argument
int run_names(int argc, wchar_t** argv);
int run_dirs(int argc, wchar_t** argv);
int run_files(int argc, wchar_t** argv);
int run_links(int argc, wchar_t** argv);
int run_xattrs(int argc, wchar_t** argv);
int run_orphans(int argc, wchar_t** argv);
int run_holdunlink(int argc, wchar_t** argv);
int run_times(int argc, wchar_t** argv);
int run_casefold(int argc, wchar_t** argv);
int run_storm(int argc, wchar_t** argv);
int run_large(int argc, wchar_t** argv);
int run_offline(int argc, wchar_t** argv);
int run_rawwrite(int argc, wchar_t** argv);
