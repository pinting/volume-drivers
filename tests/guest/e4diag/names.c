// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Converts names and link targets to the form in which ext4 stores them.

#include "e4diag.h"

#define REPARSE_TAG_WSL_LINK 0xA000001D // IO_REPARSE_TAG_LX_SYMLINK

typedef struct {
    ULONG tag;
    USHORT length;
    USHORT reserved;
    union {
        struct {
            USHORT target_offset;
            USHORT target_length;
            USHORT shown_offset;
            USHORT shown_length;
            ULONG flags;
            WCHAR names[1];
        } link;
        struct {
            ULONG version;
            CHAR target[1]; // UTF-8
        } wsl_link;
    };
} reparse_data;

static size_t encode_utf8(uint32_t c, char* out) {
    if (c < 0x80) {
        out[0] = (char)c;

        return 1;
    }

    if (c < 0x800) {
        out[0] = (char)(0xC0 | c >> 6);
        out[1] = (char)(0x80 | (c & 0x3F));

        return 2;
    }

    if (c < 0x10000) {
        out[0] = (char)(0xE0 | c >> 12);
        out[1] = (char)(0x80 | ((c >> 6) & 0x3F));
        out[2] = (char)(0x80 | (c & 0x3F));

        return 3;
    }

    out[0] = (char)(0xF0 | c >> 18);
    out[1] = (char)(0x80 | ((c >> 12) & 0x3F));
    out[2] = (char)(0x80 | ((c >> 6) & 0x3F));
    out[3] = (char)(0x80 | (c & 0x3F));

    return 4;
}

// Converts a name to UTF-8, reversing the driver's escapes. U+DC80 to U+DCFF are bytes that aren't
// valid UTF-8, and U+F001 to U+F07F are characters not allowed by Windows.
size_t convert_name(const wchar_t* name, size_t length, char* out) {
    size_t size = 0;

    for (size_t i = 0; i < length; i++) {
        uint32_t c = name[i];

        if (c >= 0xDC80 && c <= 0xDCFF) {
            out[size++] = (char)(c - 0xDC00);

            continue;
        }

        if (c >= 0xF001 && c <= 0xF07F) {
            out[size++] = (char)(c - 0xF000);

            continue;
        }

        if (c >= 0xD800 && c <= 0xDBFF && i + 1 < length && name[i + 1] >= 0xDC00 && name[i + 1] <= 0xDFFF)
            c = 0x10000 + ((c - 0xD800) << 10) + (name[++i] - 0xDC00);

        size += encode_utf8(c, out + size);
    }

    out[size] = 0;

    return size;
}

// Converts a target. Its parts are separated by backslashes, and are converted in the same way as
// names.
static void convert_target(const wchar_t* target, size_t length, char* out, size_t size) {
    size_t used = 2, start = 0;

    strcpy(out, "->");

    for (size_t i = 0; i <= length; i++) {
        if (i < length && target[i] != L'\\')
            continue;

        if (used + 4 * (i - start) + 2 > size)
            break;

        used += convert_name(target + start, i - start, out + used);
        start = i + 1;

        if (i < length)
            out[used++] = '/';
    }

    out[used] = 0;
}

void read_link_target(HANDLE h, char* out, size_t size) {
    static _Alignas(8) uint8_t buffer[16384 + 64];
    const reparse_data* data = (const reparse_data*)buffer;
    DWORD done;

    strcpy(out, "->?");

    if (!DeviceIoControl(h, FSCTL_GET_REPARSE_POINT, NULL, 0, buffer, sizeof(buffer), &done, NULL))
        return;

    if (data->tag == IO_REPARSE_TAG_SYMLINK)
        convert_target(data->link.names + data->link.target_offset / 2, data->link.target_length / 2, out, size);
    else if (data->tag == REPARSE_TAG_WSL_LINK && data->length >= 4)
        snprintf(out, size, "->%.*s", data->length - 4, data->wsl_link.target);
}
