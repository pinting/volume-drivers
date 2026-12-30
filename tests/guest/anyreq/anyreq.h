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
#define ROOM 0x10000 // size of each type of buffer
#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

// A thread that sends requests, along with its buffers.
typedef struct {
    uint64_t random;
    uint8_t* good; // the page after this isn't mapped
    uint8_t* constant;
    uint8_t* going; // another thread keeps unmapping this and mapping it again
    uint8_t* changing; // another thread keeps writing to the start of this
    REQUEST_OPLOCK_INPUT_BUFFER oplock;
    IO_STATUS_BLOCK iosb;
    HANDLE event;
    HANDLE other; // handle to a file, for requests that need a second one
    wchar_t path[MAX_PATH];
    volatile LONG done; // number of requests
    volatile LONG64 since; // time when the last request ended
    char now[160]; // the current request
    char slowest[160]; // the request that took the longest
    LONG64 longest; // the time that it took in ms
    LONG fine; // number of successful requests
} worker;

// THE_FOLDER is the test's own directory, which doesn't get deleted
typedef enum { A_FILE, A_FOLDER, THE_FOLDER } target;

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
uint8_t* choose_buffer(worker* w, ULONG size); // there aren't necessarily size bytes available

// open.c
const wchar_t* choose_name(worker* w);
HANDLE open_any(worker* w, target* what); // returns NULL on failure

// requests.c
void send_request(worker* w, HANDLE h, target what);

// remove.c, which prints any errors
bool remove_folder(const wchar_t* path);
bool make_unopenable(const wchar_t* folder);
