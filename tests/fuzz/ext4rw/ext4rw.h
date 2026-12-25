// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#include "e4.h"
#include "ondisk.h"

#define COUNT(array) (sizeof(array) / sizeof((array)[0]))
#define OPERATION_SIZE 5 // bytes of the input

extern struct e4_fs* fs;

// images.c
size_t load_images(const char* folder); // returns the size of the largest one
size_t copy_image(unsigned number, uint8_t* out); // returns its size
void patch_image(unsigned number, uint8_t* image, const uint8_t* input);

// operations.c
bool open_root(void);
void run_operation(const uint8_t* input);
void close_all(void);
