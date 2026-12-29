// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Rounds in which all threads make the same call for the same name at the same time.

#include "race.h"

typedef enum { EVERYONE, ONE, AT_MOST_ONE } winners;

typedef struct {
    const char* what;
    DWORD disposition, share;
    winners win;
    DWORD error; // error that the other threads should get
    bool exists; // whether the file exists before
    bool spelled; // half of the threads use upper case
    bool linked; // half of the threads use another name of the same file
    bool stream, directory;
} kind;

typedef struct {
    int number;
    HANDLE h;
    DWORD error;
    uint64_t id; // ID of the file that was opened
    bool created;
} taker;

static const kind kinds[] = {
    { "opened or created", OPEN_ALWAYS, SHARE_ALL, EVERYONE, 0, .exists = false },
    { "created or emptied", CREATE_ALWAYS, SHARE_ALL, EVERYONE, 0, .exists = false },
    { "created as new", CREATE_NEW, SHARE_ALL, ONE, ERROR_FILE_EXISTS, .exists = false },
    { "opened or created, spelled differently", OPEN_ALWAYS, SHARE_ALL, EVERYONE, 0, .spelled = true },
    { "stream of a new file", OPEN_ALWAYS, SHARE_ALL, EVERYONE, 0, .stream = true },
    { "new directory", 0, 0, ONE, ERROR_ALREADY_EXISTS, .directory = true },
    { "opened by all", OPEN_EXISTING, SHARE_ALL, EVERYONE, 0, .exists = true },
    // a virus scanner might have the file open, in which case nobody gets it
    { "opened alone", OPEN_EXISTING, 0, AT_MOST_ONE, ERROR_SHARING_VIOLATION, .exists = true },
    { "created alone", OPEN_ALWAYS, 0, AT_MOST_ONE, ERROR_SHARING_VIOLATION, .exists = false },
    { "opened alone by two names", OPEN_EXISTING, 0, AT_MOST_ONE, ERROR_SHARING_VIOLATION, .exists = true,
      .linked = true },
};

#define KINDS ARRAYSIZE(kinds)

static SYNCHRONIZATION_BARRIER start, opened, closed;
static taker takers[MAX_THREADS];
static const kind* now;
static wchar_t name[40], path[MAX_PATH], link[MAX_PATH], capitals[MAX_PATH], stream[MAX_PATH + 10];
static uint64_t rounds[KINDS], by_nobody[KINDS];

static const wchar_t* choose_name(const taker* t) {
    if (now->stream)
        return stream;

    if (t->number % 2 && now->linked)
        return link;

    if (t->number % 2 && now->spelled)
        return capitals;

    return path;
}

static bool has_it(const taker* t) {
    return now->directory ? t->created : t->h != INVALID_HANDLE_VALUE;
}

// Gets the file's ID, and writes a byte that's different for each thread.
static void use_file(taker* t) {
    OVERLAPPED at = { .Offset = (DWORD)t->number };
    uint8_t byte = (uint8_t)(t->number + 1);
    BY_HANDLE_FILE_INFORMATION info;
    DWORD size;

    t->created = !t->error && now->disposition != OPEN_EXISTING;

    if (GetFileInformationByHandle(t->h, &info))
        t->id = (uint64_t)info.nFileIndexHigh << 32 | info.nFileIndexLow;

    // for CREATE_ALWAYS, the next thread truncates it
    if (!WriteFile(t->h, &byte, 1, &size, &at))
        t->error = GetLastError();
    else if (t->error == ERROR_ALREADY_EXISTS)
        t->error = 0;
}

static void take(taker* t) {
    *t = (taker){ .number = t->number, .h = INVALID_HANDLE_VALUE };

    SetLastError(0);

    if (now->directory) {
        t->created = CreateDirectoryW(choose_name(t), NULL);
        t->error = GetLastError();

        return;
    }

    t->h = CreateFileW(choose_name(t), GENERIC_READ | GENERIC_WRITE, now->share, NULL, now->disposition, 0, NULL);
    t->error = GetLastError();

    if (t->h != INVALID_HANDLE_VALUE)
        use_file(t);
}

static DWORD WINAPI run_taker(void* p) {
    taker* t = p;

    while (true) {
        EnterSynchronizationBarrier(&start, 0);

        if (done)
            return 0;

        take(t);
        EnterSynchronizationBarrier(&opened, 0);
        // the main thread looks at the results
        EnterSynchronizationBarrier(&closed, 0);

        if (t->h != INVALID_HANDLE_VALUE)
            CloseHandle(t->h);

        EnterSynchronizationBarrier(&start, 0);
    }
}

// Counts how many times the name is listed in the directory.
static int count_listed(void) {
    wchar_t pattern[MAX_PATH];
    WIN32_FIND_DATAW entry;
    int count = 0;
    HANDLE h;

    make_path(pattern, L"*");

    h = FindFirstFileW(pattern, &entry);

    if (h == INVALID_HANDLE_VALUE)
        return -1;

    do
        count += !_wcsicmp(entry.cFileName, name);
    while (FindNextFileW(h, &entry));

    FindClose(h);

    return count;
}

static void check_content(void) {
    uint8_t bytes[MAX_THREADS] = { 0 };
    OVERLAPPED at = { 0 };
    DWORD got = 0;

    ReadFile(takers[0].h, bytes, sizeof(bytes), &got, &at);

    for (int i = 0; i < thread_count; i++) {
        if (got == (DWORD)thread_count && bytes[i] == i + 1)
            continue;

        fail("%s: the first one reads %lu bytes, not what all %d wrote", now->what, got, thread_count);

        return;
    }
}

static void check_taken(void) {
    int have = 0, created = 0, listed;
    uint64_t id = 0;

    for (int i = 0; i < thread_count; i++) {
        const taker* t = &takers[i];

        if (!has_it(t)) {
            if (t->error != now->error || now->win == EVERYONE)
                fail("%s: error %lu", now->what, t->error);

            continue;
        }

        if (have && t->id != id)
            fail("%s: two files of one name (%llx and %llx)", now->what, id, t->id);

        if (t->error && !now->directory)
            fail("%s: writing: error %lu", now->what, t->error);

        id = t->id;
        created += t->created;
        have++;
    }

    if ((now->win == ONE && have != 1) || (now->win == AT_MOST_ONE && have > 1))
        fail("%s: %d of them got it", now->what, have);

    if (!now->exists && now->win != AT_MOST_ONE && created != 1)
        fail("%s: %d of them were told that they created it", now->what, created);

    if (!have)
        by_nobody[now - kinds]++;
    else if (now->disposition == OPEN_ALWAYS && now->share == SHARE_ALL)
        check_content();

    listed = count_listed();

    if (listed != 1)
        fail("%s: the directory lists the name %d times", now->what, listed);
}

static bool make_file(void) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_NEW, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return false;

    CloseHandle(h);

    return !now->linked || CreateHardLinkW(link, path, NULL);
}

// A virus scanner might have it open for a moment.
static bool remove_name(const wchar_t* what) {
    for (int i = 0; i < 100; i++) {
        if (now->directory ? RemoveDirectoryW(what) : DeleteFileW(what))
            return true;

        if (GetLastError() != ERROR_SHARING_VIOLATION)
            return false;

        Sleep(20);
    }

    return false;
}

static void do_round(unsigned round) {
    swprintf(name, ARRAYSIZE(name), L"NAME %u.TMP", round);
    make_path(capitals, name);
    swprintf(name, ARRAYSIZE(name), L"Link %u.tmp", round);
    make_path(link, name);
    swprintf(name, ARRAYSIZE(name), L"Name %u.tmp", round);
    make_path(path, name);
    swprintf(stream, ARRAYSIZE(stream), L"%ls:stream", path);

    if (now->exists && !make_file()) {
        fail("%s: making the file: error %lu", now->what, GetLastError());

        return;
    }

    EnterSynchronizationBarrier(&start, 0);
    EnterSynchronizationBarrier(&opened, 0);
    check_taken();
    EnterSynchronizationBarrier(&closed, 0);
    EnterSynchronizationBarrier(&start, 0);

    rounds[now - kinds]++;

    if (!remove_name(path) || (now->linked && !remove_name(link)))
        fail("%s: deleting it: error %lu", now->what, GetLastError());

    if (GetFileAttributesW(path) != INVALID_FILE_ATTRIBUTES)
        fail("%s: it's still there after it was deleted", now->what);
}

static void print_rounds(void) {
    for (size_t i = 0; i < KINDS; i++) {
        printf("%s: %llu times", kinds[i].what, rounds[i]);

        if (by_nobody[i])
            printf(" (%llu times by nobody)", by_nobody[i]);

        printf("\n");

        // a virus scanner can't be responsible every single time
        if (rounds[i] > 20 && by_nobody[i] > rounds[i] / 2)
            fail("%s: hardly anybody gets it", kinds[i].what);
    }
}

void race_rounds(DWORD abilities, DWORD milliseconds) {
    ULONGLONG end = GetTickCount64() + milliseconds;
    HANDLE threads[MAX_THREADS];

    InitializeSynchronizationBarrier(&start, thread_count + 1, -1);
    InitializeSynchronizationBarrier(&opened, thread_count + 1, -1);
    InitializeSynchronizationBarrier(&closed, thread_count + 1, -1);

    for (int i = 0; i < thread_count; i++) {
        takers[i].number = i;
        threads[i] = CreateThread(NULL, 0, run_taker, &takers[i], 0, NULL);
    }

    for (unsigned round = 0; GetTickCount64() < end && failures < MAX_FAILURES; round++) {
        now = &kinds[round % KINDS];

        if (now->stream && !(abilities & FILE_NAMED_STREAMS))
            continue;

        if (now->linked && !(abilities & FILE_SUPPORTS_HARD_LINKS))
            continue;

        do_round(round);
    }

    done = true;

    EnterSynchronizationBarrier(&start, 0);
    WaitForMultipleObjects(thread_count, threads, TRUE, INFINITE);
    print_rounds();
}
