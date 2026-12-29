// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Opens files, streams, directories, the volume and control devices.

#include "anyreq.h"

const wchar_t* choose_name(worker* w) {
    static const wchar_t* const names[] = {
        L"file1", L"file2", L"file3", L"file4", L"sparse", L"folder", L"folder\\inner", L"file1:stream", L"file2:other",
        L"folder:stream", L"file3:DOSATTRIB", L"file4:EA", L"file5:a",
    };

    return names[below(w, ARRAYSIZE(names))];
}

// Chooses a path in the directory and returns its type.
static target choose_inside(worker* w) {
    const wchar_t* name = choose_name(w);

    swprintf(w->path, MAX_PATH, L"\\??\\%ls\\%ls", dir, name);

    return wcscmp(name, L"folder") ? A_FILE : A_FOLDER;
}

static ULONG choose_options(worker* w, target what) {
    ULONG options = 0;

    if (!below(w, 6))
        options |= FILE_NO_INTERMEDIATE_BUFFERING;

    if (!below(w, 6))
        options |= FILE_WRITE_THROUGH;

    if (!below(w, 12) && what != THE_FOLDER)
        options |= FILE_DELETE_ON_CLOSE;

    if (!below(w, 4))
        options |= FILE_OPEN_REPARSE_POINT;

    return options;
}

static HANDLE open_path(worker* w, ULONG disposition, ULONG options) {
    static const ACCESS_MASK accesses[] = {
        MAXIMUM_ALLOWED, GENERIC_READ, GENERIC_READ | GENERIC_WRITE | DELETE, FILE_READ_ATTRIBUTES, 0,
        FILE_WRITE_ATTRIBUTES, FILE_READ_EA | FILE_WRITE_EA,
    };

    LARGE_INTEGER size = { .QuadPart = below(w, 8) ? 0 : (LONGLONG)choose_number(w) };
    ACCESS_MASK access = accesses[below(w, ARRAYSIZE(accesses))];
    ULONG share = below(w, 10) ? SHARE_ALL : below(w, 8);
    OBJECT_ATTRIBUTES attributes;
    IO_STATUS_BLOCK iosb;
    UNICODE_STRING name;
    HANDLE h;

    if (options & FILE_DELETE_ON_CLOSE)
        access |= DELETE;

    RtlInitUnicodeString(&name, w->path);
    InitializeObjectAttributes(&attributes, &name, OBJ_CASE_INSENSITIVE, NULL, NULL);

    if (!NT_SUCCESS(NtCreateFile(&h, access, &attributes, &iosb, &size, FILE_ATTRIBUTE_NORMAL, share, disposition,
                                 options, NULL, 0)))
        return NULL;

    return h;
}

HANDLE open_any(worker* w, target* what) {
    ULONG disposition = FILE_OPEN, options = 0, dice = below(w, 20);

    *what = A_FILE;

    if (dice == 0)
        swprintf(w->path, MAX_PATH, L"\\??\\%.2ls", dir); // the volume
    else if (dice == 1) {
        swprintf(w->path, MAX_PATH, L"\\??\\%.3ls", dir); // its root directory

        *what = A_FOLDER;
    } else if (dice == 2 && device_count > 0)
        swprintf(w->path, MAX_PATH, L"%ls", devices[below(w, (uint32_t)device_count)]);
    else if (dice == 3) {
        swprintf(w->path, MAX_PATH, L"\\??\\%ls", dir);

        *what = THE_FOLDER;
    } else {
        *what = choose_inside(w);
        disposition = FILE_OPEN_IF;

        if (*what == A_FOLDER)
            options = FILE_DIRECTORY_FILE;
    }

    return open_path(w, disposition, options | choose_options(w, *what));
}
