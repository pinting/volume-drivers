// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checksums of the contents of files and of their extended attributes.

#include "e4diag.h"
#include <winternl.h>

#define ATTRIBUTES_MAX 512

NTSTATUS NTAPI NtQueryEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, BOOLEAN, PVOID, ULONG, PULONG, BOOLEAN);

typedef struct {
    ULONG next;
    UCHAR flags;
    UCHAR name_length;
    USHORT value_length;
    CHAR name[1]; // followed by a null and the value
} attribute;

static uint32_t update_crc32c(uint32_t crc, const void* data, size_t size) {
    static uint32_t table[256];
    const uint8_t* bytes = data;

    if (!table[1]) {
        for (uint32_t i = 0; i < 256; i++) {
            uint32_t c = i;

            for (int k = 0; k < 8; k++)
                c = c & 1 ? (c >> 1) ^ 0x82F63B78 : c >> 1;

            table[i] = c;
        }
    }

    for (size_t i = 0; i < size; i++)
        crc = table[(crc ^ bytes[i]) & 0xFF] ^ (crc >> 8);

    return crc;
}

// Writes the checksum of the contents, or !ERROR.
void describe_contents(const wchar_t* path, char* out, size_t size) {
    static uint8_t data[1 << 20];
    HANDLE h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL,
                           OPEN_EXISTING, FILE_FLAG_SEQUENTIAL_SCAN, NULL);
    uint32_t crc = ~0u;
    DWORD done;
    BOOL ok;

    if (h == INVALID_HANDLE_VALUE) {
        snprintf(out, size, "!%lu", GetLastError());

        return;
    }

    while ((ok = ReadFile(h, data, sizeof(data), &done, NULL)) && done)
        crc = update_crc32c(crc, data, done);

    if (ok)
        snprintf(out, size, "%08x", ~crc);
    else
        snprintf(out, size, "!%lu", GetLastError());

    CloseHandle(h);
}

static int compare(const void* a, const void* b) {
    return strcmp(*(char* const*)a, *(char* const*)b);
}

static char* describe_attribute(const attribute* a) {
    const char* value = a->name + a->name_length + 1;
    char* text = malloc(400);

    snprintf(text, 400, "user.%.*s=%u:%08x", a->name_length, a->name, a->value_length,
             ~update_crc32c(~0u, value, a->value_length));

    return text;
}

// Writes a sorted list user.NAME=size:crc;..., or - if there aren't any.
void describe_attributes(HANDLE h, char* out, size_t size) {
    static _Alignas(8) uint8_t buffer[256 * 1024];
    const attribute* a = (const attribute*)buffer;
    char* texts[ATTRIBUTES_MAX];
    IO_STATUS_BLOCK iosb;
    int count = 0;

    strcpy(out, "-");

    if (!NT_SUCCESS(NtQueryEaFile(h, &iosb, buffer, sizeof(buffer), FALSE, NULL, 0, NULL, TRUE)))
        return;

    texts[count++] = describe_attribute(a);

    while (a->next && count < ATTRIBUTES_MAX) {
        a = (const attribute*)((const uint8_t*)a + a->next);
        texts[count++] = describe_attribute(a);
    }

    qsort(texts, count, sizeof(*texts), compare);

    out[0] = 0;

    for (int i = 0; i < count; i++) {
        size_t used = strlen(out);

        snprintf(out + used, size - used, "%s%s", i ? ";" : "", texts[i]);
        free(texts[i]);
    }
}
