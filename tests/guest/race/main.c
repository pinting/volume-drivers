// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Programs that create or open the same name at the same moment, for test F39.
//
//   race <directory> <threads> <seconds>
//
// In each round, threads that start together make the same call for the same name. A name is one file, whoever
// was first: all who open it or create it if needed have the same one, one alone creates a file that must be
// new, and one alone gets a file that it doesn't share. Afterwards the directory lists the name once, and once
// it's deleted it's gone.
//
// Then the threads open, create, empty, replace and delete one name for a while, each as it likes. Whoever creates
// the file if it isn't there gets one; only a file about to be deleted may refuse it.
//
// Last, whether what a thread has written stays: while others open and close the file (the last close may empty the
// file's cache), and while another one cuts the file short (it's all there then, or behind the end). And whether the
// space of a deleted or replaced file is free again when all who had it open have closed it at once.
//
// Then threads list one directory through the same handle, which must not stop Windows.
//
// Prints how often each kind was tried, and RACE_OK or what went wrong.

#include "race.h"

const wchar_t* directory;
int thread_count;
volatile bool done;
volatile LONG failures;

void fail(const char* format, ...) {
    char text[600];
    va_list arguments;

    va_start(arguments, format);
    vsnprintf(text, sizeof(text), format, arguments);
    va_end(arguments);

    if (InterlockedIncrement(&failures) <= MAX_FAILURES)
        printf("FAIL %s\n", text);
}

void run_threads(LPTHREAD_START_ROUTINE run, DWORD milliseconds) {
    HANDLE threads[MAX_THREADS];

    done = false;

    for (int i = 0; i < thread_count; i++)
        threads[i] = CreateThread(NULL, 0, run, (void*)(uintptr_t)i, 0, NULL);

    Sleep(milliseconds);

    done = true;

    WaitForMultipleObjects(thread_count, threads, TRUE, INFINITE);

    for (int i = 0; i < thread_count; i++)
        CloseHandle(threads[i]);
}

void make_path(wchar_t* path, const wchar_t* name) {
    swprintf(path, MAX_PATH, L"%ls\\%ls", directory, name);
}

int wmain(int argc, wchar_t** argv) {
    wchar_t volume[MAX_PATH], system[32];
    DWORD milliseconds, abilities;

    setvbuf(stdout, NULL, _IONBF, 0);

    thread_count = argc == 4 ? _wtoi(argv[2]) : 0;

    if (thread_count < 2 || thread_count > MAX_THREADS) {
        printf("usage: race <directory> <threads> <seconds>\n");

        return 2;
    }

    directory = argv[1];
    milliseconds = _wtoi(argv[3]) * 1000;

    CreateDirectoryW(directory, NULL);
    GetVolumePathNameW(directory, volume, MAX_PATH);

    if (!GetVolumeInformationW(volume, NULL, 0, NULL, NULL, &abilities, system, ARRAYSIZE(system))) {
        printf("FAIL asking for the file system's abilities: error %lu\n", GetLastError());

        return 1;
    }

    race_rounds(abilities, milliseconds / 2);
    churn(milliseconds / 4);
    check_written(milliseconds / 8);
    check_names(milliseconds / 8);
    check_deleted(milliseconds / 4);
    check_listed(milliseconds / 8);
    check_mapped(wcscmp(system, L"NTFS")); // (which refuses it at once)

    if (failures)
        return 1;

    printf("RACE_OK\n");

    return 0;
}
