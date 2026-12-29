// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winioctl.h>
#include <winternl.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

typedef void (*request_fn)(int i); // i is the number of the request

// main.c
extern wchar_t dir[MAX_PATH];
extern wchar_t volume[8];
extern char buf[65536];

const wchar_t* get_path(const wchar_t* name); // the result stays valid for the next three calls
HANDLE open_file(const wchar_t* name, DWORD access, DWORD share, DWORD disposition, DWORD flags);
HANDLE open_rw(const wchar_t* name); // creates the file if necessary
void close(HANDLE h); // h can be INVALID_HANDLE_VALUE
void fail(const char* what, int where);

#define ON_DISK_PIECES 7 // in units of 64 KiB, for the file of read_from_disk, where each piece has its own letter

// count.c
void check_leak(const char* name, request_fn run, int times);

// open.c
void open_close(int i);
void open_root(int i);
void open_missing(int i);
void open_missing_folder(int i);
void open_below_file(int i);
void open_bad_name(int i);
void open_long_name(int i);
void create_existing(int i);
void create_folder_existing(int i);
void open_folder_as_file(int i);
void open_hidden_wrongly(int i);
void open_readonly(int i);
void violate_sharing(int i);
void overwrite(int i);
void create_delete(int i);
void delete_on_close(int i);
void delete_posix(int i);
void create_folder(int i);
void delete_full_folder(int i);
void open_by_id(int i);
void use_symlink(int i);
void open_through_link(int i);

// data.c
void write_small(int i);
void write_large(int i);
void write_flushed(int i);
void use_unbuffered(int i);
void read_small(int i);
void read_overlapped(int i);
void read_from_disk(int i);
void resize(int i);
void allocate(int i);
void map(int i);
void use_sparse_file(int i);
void compress(int i);
void clone(int i);

// names.c
void rename_there_and_back(int i);
void rename_across(int i);
void rename_folder(int i);
void rename_onto(int i);
void rename_below_itself(int i);
void rename_replacing(int i);
void replace_file(int i);
void rename_posix(int i);
void link_unlink(int i);
void link_existing(int i);
void list_link_names(int i);
void write_stream(int i);
void delete_stream(int i);
void open_missing_stream(int i);
void list_streams(int i);
void list_all(int i);
void list_some(int i);
void list_none(int i);
void list_classes(int i);

// attributes.c
void query_all(int i);
void query_folder(int i);
void query_volume(int i);
void set_wrongly(int i);
void set_times(int i);
void set_attributes(int i);
void set_security(int i);
void use_eas(int i);
void use_reparse_points(int i);
void get_object_id(int i);

// control.c
void lock_bytes(int i);
void request_oplock(int i);
void watch_folder(int i);
void send_controls(int i);
void use_volume(int i);
void flush_volume(int i);
