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

#define THREADS 6
#define ROOM 0x10000 // of each kind of buffer
#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

// A thread that sends requests, and what it needs for them.
typedef struct {
    uint64_t random;
    uint8_t* good; // nothing comes behind it
    uint8_t* constant;
    uint8_t* going; // another thread takes it away, and gives it back
    REQUEST_OPLOCK_INPUT_BUFFER oplock;
    IO_STATUS_BLOCK iosb;
    HANDLE event;
    HANDLE other; // a file's, for requests that take one
    wchar_t path[MAX_PATH];
    volatile LONG done; // requests
    volatile LONG64 since; // the time when the last one ended
    char now[160]; // what it is doing
    char slowest[160]; // what took the longest
    LONG64 longest; // and how long, in ms
    LONG fine; // those that succeeded
} worker;

typedef enum { A_FILE, A_FOLDER, THE_FOLDER } target; // THE_FOLDER: the one of the test, which stays

// main.c
extern const wchar_t* dir;
extern wchar_t** devices;
extern int device_count;

// buffers.c
void init_worker(worker* w, int number, uint64_t seed);
uint64_t next_random(worker* w);
uint32_t below(worker* w, uint32_t n);
uint64_t choose_number(worker* w);
ULONG choose_size(worker* w);
uint8_t* choose_buffer(worker* w, ULONG size); // size bytes may be there, or not

// open.c
const wchar_t* choose_name(worker* w);
HANDLE open_any(worker* w, target* what); // NULL if that failed

// requests.c
void send_request(worker* w, HANDLE h, target what);

// remove.c (they print what went wrong)
bool remove_folder(const wchar_t* path);
bool make_unopenable(const wchar_t* folder);
