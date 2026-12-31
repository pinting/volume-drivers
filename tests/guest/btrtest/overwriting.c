// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Several threads overwrite the same file, which has extended attributes and streams, while others
// read its attributes (test B63).

#include "btrtest.h"

#define OVERWRITERS 6
#define READERS     3

NTSTATUS NTAPI NtQueryEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, BOOLEAN, PVOID, ULONG, PULONG, BOOLEAN);

typedef struct {
    ULONG next;
    UCHAR flags, name_len;
    USHORT value_len;
    char text[208];
} attribute;

static const wchar_t* path;
static volatile LONG rounds, queries, wrong;
static volatile bool stop;

static void unexpected(const char* what, NTSTATUS status) {
    if (InterlockedIncrement(&wrong) <= 10)
        printf("%s: %08lx\n", what, (ULONG)status);
}

// The value is the same letter many times, so that a mix of two is noticed.
static void make_attribute(attribute* a, char letter) {
    memset(a, 0, sizeof(*a));
    a->name_len = 4;
    a->value_len = 200;
    memcpy(a->text, "TEST", 5);
    memset(a->text + 5, letter, a->value_len);
}

static NTSTATUS overwrite(const UNICODE_STRING* name, attribute* a, HANDLE* h) {
    OBJECT_ATTRIBUTES oa;
    IO_STATUS_BLOCK iosb;

    InitializeObjectAttributes(&oa, (UNICODE_STRING*)name, OBJ_CASE_INSENSITIVE, NULL, NULL);

    return NtCreateFile(h, GENERIC_READ | GENERIC_WRITE | SYNCHRONIZE, &oa, &iosb, NULL, FILE_ATTRIBUTE_NORMAL, SHARE_ALL,
                        5 /* FILE_OVERWRITE_IF */, 0x20 /* FILE_SYNCHRONOUS_IO_NONALERT */, a, a ? sizeof(*a) : 0);
}

static DWORD WINAPI overwriter(void* param) {
    uint32_t number = (uint32_t)(uintptr_t)param;
    wchar_t full[MAX_PATH], stream[MAX_PATH];
    UNICODE_STRING name;

    swprintf(full, MAX_PATH, L"\\??\\%ls", path);
    RtlInitUnicodeString(&name, full);

    for (uint32_t i = 0; !stop; i++) {
        attribute a;
        NTSTATUS status;
        HANDLE h, s;

        make_attribute(&a, (char)('a' + (number + i) % 26));
        status = overwrite(&name, i % 4 == 3 ? NULL : &a, &h); // sometimes without any

        if (!NT_SUCCESS(status)) {
            unexpected("overwriting", status);
            continue;
        }

        swprintf(stream, MAX_PATH, L"%ls:stream%u", path, (number + i) % 3);
        s = CreateFileW(stream, GENERIC_WRITE, SHARE_ALL, NULL, OPEN_ALWAYS, 0, NULL);

        // it might be deleted by one of the others at any time
        if (s != INVALID_HANDLE_VALUE) {
            DWORD n;

            WriteFile(s, "stream", 6, &n, NULL);
            CloseHandle(s);
        }

        CloseHandle(h);
        InterlockedIncrement(&rounds);
    }

    return 0;
}

static DWORD WINAPI reader(void* param) {
    HANDLE h = open_path(path, FILE_READ_EA | SYNCHRONIZE, OPEN_EXISTING);

    while (!stop) {
        IO_STATUS_BLOCK iosb;
        attribute a = { 0 };
        NTSTATUS status = NtQueryEaFile(h, &iosb, &a, sizeof(a), FALSE, NULL, 0, NULL, TRUE);

        if (status == STATUS_NO_EAS_ON_FILE)
            continue;

        if (!NT_SUCCESS(status))
            unexpected("reading the attributes", status);
        else if (a.name_len != 4 || a.value_len != 200 || memcmp(a.text, "TEST", 5) || memcmp(a.text + 5, a.text + 6, 199))
            unexpected("the attributes are wrong", status);

        InterlockedIncrement(&queries);
    }

    CloseHandle(h);

    return 0;
}

int run_overwriting(int argc, wchar_t** argv) {
    HANDLE threads[OVERWRITERS + READERS];

    path = argv[0];
    put_text(path, "first");

    for (uintptr_t i = 0; i < OVERWRITERS + READERS; i++) {
        threads[i] = CreateThread(NULL, 0, i < OVERWRITERS ? overwriter : reader, (void*)i, 0, NULL);
        if (!threads[i])
            die("CreateThread");
    }

    Sleep(wcstoul(argv[1], NULL, 10) * 1000);
    stop = true;

    // one that never comes back is a deadlock
    if (WaitForMultipleObjects(OVERWRITERS + READERS, threads, TRUE, 60000) != WAIT_OBJECT_0)
        die("waiting for the threads");

    put_text(path, "last");
    printf("OVERWRITING rounds=%ld queries=%ld wrong=%ld\nOVERWRITING_OK\n", rounds, queries, wrong);

    return 0;
}
