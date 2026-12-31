// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Programs that create or open the same name at the same time, for test F39.
//
//     race <directory> <threads> <seconds>
//
// In each round, all threads make the same call for the same name at the same time. There can only
// be one file with this name, whoever was first. If they open it, or create it if necessary, they
// all get the same one. If it has to be new only one thread can create it, and if it's not shared
// only one can open it. Afterwards the name is listed once in the directory, and is gone once it's
// been deleted.
//
// After that, the threads randomly open, create, truncate, replace and delete the same name for a
// while. Anybody creating the file if it isn't there has to get one, unless it's about to be
// deleted.
//
// We then check that data written by a thread doesn't get lost, both while others open and close
// the file (as the last close can purge the cache), and while another thread truncates it (in which
// case it's either complete or beyond the end). We also check that the space of a deleted or
// replaced file becomes free if everybody closes it at the same moment.
//
// Finally, the threads list a directory using the same handle, which mustn't crash Windows, and
// list junctions while others make, rename and delete them, which mustn't hang.
//
// Prints how often each action was tried, and either RACE_OK or what went wrong.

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

    if (abilities & FILE_SUPPORTS_REPARSE_POINTS)
        check_junctions(milliseconds / 8);

    check_mapped(wcscmp(system, L"NTFS")); // NTFS refuses this straight away

    if (failures)
        return 1;

    printf("RACE_OK\n");

    return 0;
}
