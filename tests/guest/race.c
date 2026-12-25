/* SPDX-License-Identifier: LGPL-2.1-or-later
 * Copyright (C) 2026 Dénes Tornyi */

/* Programs that create or open the same name at the same moment, for test F39.
 *
 *   race <directory> <threads> <seconds>
 *
 * In each round, threads that start together make the same call for the same name. A name is one file, whoever
 * was first: all who open it or create it if needed have the same one, one alone creates a file that must be
 * new, and one alone gets a file that it doesn't share. Afterwards the directory lists the name once, and once
 * it's deleted it's gone.
 *
 * Then the threads open, create, empty, replace and delete one name for a while, each as it likes. Whoever creates
 * the file if it isn't there gets one; only a file about to be deleted may refuse it.
 *
 * Last, whether what a thread has written stays: while others open and close the file (the last close may empty the
 * file's cache), and while another one cuts the file short (it's all there then, or behind the end).
 *
 * Prints how often each kind was tried, and RACE_OK or what went wrong.
 */

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdarg.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define MAX_THREADS 32
#define ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

typedef enum { EVERYONE, ONE, AT_MOST_ONE } winners;

/* what the threads of a round do */
static const struct {
    const char* what;
    DWORD disposition, share;
    winners win;
    DWORD error;                        /* what the others get */
    bool exists;                        /* the file is there before */
    bool spelled;                       /* half of them write the name in capitals */
    bool linked;                        /* half of them open another name of the same file */
    bool stream, directory;
} kind[] = {
    { "opened or created", OPEN_ALWAYS, ALL, EVERYONE, 0, .exists = false },
    { "created or emptied", CREATE_ALWAYS, ALL, EVERYONE, 0, .exists = false },
    { "created as new", CREATE_NEW, ALL, ONE, ERROR_FILE_EXISTS, .exists = false },
    { "opened or created, spelled differently", OPEN_ALWAYS, ALL, EVERYONE, 0, .spelled = true },
    { "stream of a new file", OPEN_ALWAYS, ALL, EVERYONE, 0, .stream = true },
    { "new directory", 0, 0, ONE, ERROR_ALREADY_EXISTS, .directory = true },
    { "opened by all", OPEN_EXISTING, ALL, EVERYONE, 0, .exists = true },
    /* (a virus scanner may have the file open: then nobody gets it) */
    { "opened alone", OPEN_EXISTING, 0, AT_MOST_ONE, ERROR_SHARING_VIOLATION, .exists = true },
    { "created alone", OPEN_ALWAYS, 0, AT_MOST_ONE, ERROR_SHARING_VIOLATION, .exists = false },
    { "opened alone by two names", OPEN_EXISTING, 0, AT_MOST_ONE, ERROR_SHARING_VIOLATION, .exists = true,
      .linked = true },
};
#define KINDS (int)(sizeof(kind) / sizeof(kind[0]))

typedef struct {
    int nr;
    HANDLE h;
    DWORD error;
    uint64_t file;
    bool created;
} taker;

static SYNCHRONIZATION_BARRIER start, opened, closed;
static taker taken[MAX_THREADS];
static wchar_t path[MAX_PATH], other[MAX_PATH], capitals[MAX_PATH], stream[MAX_PATH + 10];
static int now;
static volatile bool done;
static volatile LONG failures;

static void fail(const char* fmt, ...) {
    va_list ap;

    va_start(ap, fmt);
    printf("FAIL %s: ", kind[now].what);
    vprintf(fmt, ap);
    printf("\n");
    va_end(ap);

    failures++;
}

static DWORD WINAPI take(void* arg) {
    taker* t = arg;

    for (;;) {
        EnterSynchronizationBarrier(&start, 0);

        if (done)
            return 0;

        const wchar_t* name = path;

        if (kind[now].stream)
            name = stream;
        else if (t->nr % 2)
            name = kind[now].linked ? other : kind[now].spelled ? capitals : path;

        BY_HANDLE_FILE_INFORMATION info;

        t->h = INVALID_HANDLE_VALUE;
        t->file = 0;

        SetLastError(0);

        if (kind[now].directory) {
            t->created = CreateDirectoryW(name, NULL);
            t->error = GetLastError();
        } else {
            t->h = CreateFileW(name, GENERIC_READ | GENERIC_WRITE, kind[now].share, NULL, kind[now].disposition, 0,
                               NULL);

            t->error = GetLastError();
            t->created = t->h != INVALID_HANDLE_VALUE && !t->error && kind[now].disposition != OPEN_EXISTING;

            if (t->h != INVALID_HANDLE_VALUE) {
                OVERLAPPED o = { .Offset = (DWORD)t->nr };
                uint8_t b = (uint8_t)(t->nr + 1);
                DWORD n;

                if (GetFileInformationByHandle(t->h, &info))
                    t->file = (uint64_t)info.nFileIndexHigh << 32 | info.nFileIndexLow;

                /* (with CREATE_ALWAYS, the next one empties it) */
                if (!WriteFile(t->h, &b, 1, &n, &o))
                    t->error = GetLastError();
                else if (t->error == ERROR_ALREADY_EXISTS)
                    t->error = 0;
            }
        }

        EnterSynchronizationBarrier(&opened, 0);
        /* the main thread looks at it */
        EnterSynchronizationBarrier(&closed, 0);

        if (t->h != INVALID_HANDLE_VALUE)
            CloseHandle(t->h);

        EnterSynchronizationBarrier(&start, 0);
    }
}

/* how often the directory lists the name */
static int listed(const wchar_t* dir, const wchar_t* name) {
    wchar_t all[MAX_PATH];
    WIN32_FIND_DATAW d;
    int n = 0;

    _snwprintf(all, MAX_PATH, L"%ls\\*", dir);

    HANDLE f = FindFirstFileW(all, &d);

    if (f == INVALID_HANDLE_VALUE)
        return -1;

    do
        n += !_wcsicmp(d.cFileName, name);
    while (FindNextFileW(f, &d));

    FindClose(f);

    return n;
}

static bool make_file(const wchar_t* name) {
    HANDLE h = CreateFileW(name, GENERIC_WRITE, 0, NULL, CREATE_NEW, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return false;

    CloseHandle(h);

    return true;
}

/* a scanner may have it open for a moment */
static bool remove_name(const wchar_t* name) {
    for (int i = 0; i < 100; i++) {
        if (kind[now].directory ? RemoveDirectoryW(name) : DeleteFileW(name))
            return true;

        if (GetLastError() != ERROR_SHARING_VIOLATION)
            return false;

        Sleep(20);
    }

    return false;
}

static void check(const wchar_t* dir, const wchar_t* name, int threads, uint64_t* nobody) {
    int have = 0, created = 0;
    uint64_t file = 0;

    for (int i = 0; i < threads; i++) {
        const taker* t = &taken[i];

        if (kind[now].directory ? t->created : t->h != INVALID_HANDLE_VALUE) {
            have++;
            created += t->created;

            if (file && t->file != file)
                fail("two files of one name (%llx and %llx)", (unsigned long long)file, (unsigned long long)t->file);

            file = t->file;

            if (t->error)
                fail("writing: error %lu", t->error);
        } else if (t->error != kind[now].error || kind[now].win == EVERYONE)
            fail("error %lu", t->error);
    }

    if (kind[now].win == ONE ? have != 1 : kind[now].win == AT_MOST_ONE && have > 1)
        fail("%d of them got it", have);

    if (!kind[now].exists && kind[now].win != AT_MOST_ONE && created != 1)
        fail("%d of them were told that they created it", created);

    *nobody += !have;

    if (kind[now].disposition == OPEN_ALWAYS && kind[now].share == ALL && have) {
        uint8_t b[MAX_THREADS] = { 0 };
        OVERLAPPED o = { 0 };
        DWORD n = 0;

        ReadFile(taken[0].h, b, sizeof(b), &n, &o);

        for (int i = 0; i < threads; i++)
            if (n != (DWORD)threads || b[i] != i + 1) {
                fail("the first one reads %lu bytes, not what all %d wrote", n, threads);

                break;
            }
    }

    int l = listed(dir, name);

    if (l != 1)
        fail("the directory lists the name %d times", l);
}

/* ---- everything at once ---- */

enum { OPEN_IT, EMPTY_IT, REPLACE_IT, DELETE_IT, DOINGS };
static const char* const doing[DOINGS] = { "opened or created", "created or emptied", "replaced", "deleted" };
#define ERRORS 2000
static volatile LONG outcome[DOINGS][ERRORS];

static DWORD WINAPI churn(void* arg) {
    taker* t = arg;
    uint32_t x = 12345 + 977 * (uint32_t)t->nr;
    wchar_t mine[MAX_PATH + 10];

    _snwprintf(mine, MAX_PATH + 10, L"%ls.%d", path, t->nr);

    while (!done) {
        DWORD error = 0, n;
        HANDLE h;

        x = x * 1103515245u + 12345u;
        int what = (x >> 16) % DOINGS;
        const wchar_t* name = what == REPLACE_IT ? mine : path;

        if (what != DELETE_IT) {
            h = CreateFileW(name, GENERIC_READ | GENERIC_WRITE, ALL, NULL,
                            what == OPEN_IT ? OPEN_ALWAYS : CREATE_ALWAYS, 0, NULL);

            if (h == INVALID_HANDLE_VALUE)
                error = GetLastError();
            else {
                if (!WriteFile(h, "race", 4, &n, NULL))
                    error = GetLastError();

                CloseHandle(h);
            }
        }

        if (!error && what == REPLACE_IT && !MoveFileExW(mine, path, MOVEFILE_REPLACE_EXISTING))
            error = GetLastError();

        if (what == DELETE_IT && !DeleteFileW(path))
            error = GetLastError();

        InterlockedIncrement(&outcome[what][error < ERRORS ? error : ERRORS - 1]);
    }

    DeleteFileW(mine);

    return 0;
}

static void all_at_once(int threads, DWORD milliseconds) {
    HANDLE thread[MAX_THREADS];

    done = false;

    for (int i = 0; i < threads; i++)
        thread[i] = CreateThread(NULL, 0, churn, &taken[i], 0, NULL);

    Sleep(milliseconds);

    done = true;

    WaitForMultipleObjects(threads, thread, TRUE, INFINITE);

    for (int i = 0; i < DOINGS; i++) {
        printf("all at once, %s:", doing[i]);

        for (int e = 0; e < ERRORS; e++)
            if (outcome[i][e] && e)
                printf(", error %d %ld times", e, outcome[i][e]);
            else if (outcome[i][e])
                printf(" %ld times", outcome[i][e]);

        printf("\n");

        for (int e = 1; e < ERRORS; e++)
            if (outcome[i][e] && e != ERROR_ACCESS_DENIED && e != ERROR_SHARING_VIOLATION &&
                !(i == DELETE_IT && e == ERROR_FILE_NOT_FOUND)) {
                printf("FAIL all at once, %s: error %d\n", doing[i], e);

                failures++;
            }
    }

    DeleteFileW(path);

    if (GetFileAttributesW(path) != INVALID_FILE_ATTRIBUTES) {
        printf("FAIL all at once: the file is still there after it was deleted\n");

        failures++;
    }
}

/* ---- what was written stays ---- */

static volatile LONG written, cut;

static void lost(const char* what, const char* how, uint64_t n) {
    printf("FAIL %s: write %llu %s\n", what, (unsigned long long)n, how);
    InterlockedIncrement(&failures);
}

/* every thread writes in its own page of the file, and looks for that with another handle */
static DWORD WINAPI own_page(void* arg) {
    taker* t = arg;
    uint64_t n = 0;

    while (!done && failures < 20) {
        uint64_t mine = ++n << 8 | (uint64_t)t->nr, found = 0;
        OVERLAPPED at = { .Offset = (DWORD)t->nr * 8192 };
        DWORD got = 0;
        HANDLE h = CreateFileW(path, GENERIC_WRITE, ALL, NULL, OPEN_EXISTING, 0, NULL);

        if (h == INVALID_HANDLE_VALUE || !WriteFile(h, &mine, sizeof(mine), &got, &at)) {
            printf("FAIL written and closed: error %lu\n", GetLastError());
            InterlockedIncrement(&failures);
        }

        CloseHandle(h);

        h = CreateFileW(path, GENERIC_READ, ALL, NULL, OPEN_EXISTING, 0, NULL);

        if (h == INVALID_HANDLE_VALUE || !ReadFile(h, &found, sizeof(found), &got, &at) || got != sizeof(found) ||
            found != mine)
            lost("written and closed", "is gone", n);

        CloseHandle(h);
        InterlockedIncrement(&written);
    }

    return 0;
}

/* one thread writes behind the end, all the others cut the file there */
#define END (1 << 20)
static DWORD WINAPI cut_short(void* arg) {
    taker* t = arg;
    HANDLE h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, ALL, NULL, OPEN_EXISTING, 0, NULL);
    uint64_t n = 0, block[512], found[512];

    while (!done && failures < 20) {
        if (t->nr) {
            FILE_END_OF_FILE_INFO e = { .EndOfFile.QuadPart = END + 100 };

            if (!SetFileInformationByHandle(h, FileEndOfFileInfo, &e, sizeof(e))) {
                printf("FAIL cutting the file short: error %lu\n", GetLastError());
                InterlockedIncrement(&failures);
            }

            InterlockedIncrement(&cut);
            Sleep(0);

            continue;
        }

        OVERLAPPED at = { .Offset = END + (DWORD)(n % 64) * 65536 + 65536 };
        DWORD got = 0;

        n++;

        for (int i = 0; i < 512; i++)
            block[i] = n;

        if (!WriteFile(h, block, sizeof(block), &got, &at)) {
            printf("FAIL writing behind the end: error %lu\n", GetLastError());
            InterlockedIncrement(&failures);
        }

        got = 0;

        if (!ReadFile(h, found, sizeof(found), &got, &at) && GetLastError() != ERROR_HANDLE_EOF)
            lost("cut short", "can't be read", n);

        for (DWORD i = 0; i < got / 8; i++)
            if (found[i] != n) {
                lost("cut short", "is gone, though it's before the end", n);

                break;
            }
    }

    CloseHandle(h);

    return 0;
}

static void what_is_written_stays(int threads, DWORD milliseconds, LPTHREAD_START_ROUTINE run) {
    HANDLE thread[MAX_THREADS];
    LARGE_INTEGER size = { .QuadPart = END + 100 };
    HANDLE h = CreateFileW(path, GENERIC_WRITE, ALL, NULL, CREATE_ALWAYS, 0, NULL);

    if (h == INVALID_HANDLE_VALUE || !SetFilePointerEx(h, size, NULL, FILE_BEGIN) || !SetEndOfFile(h)) {
        printf("FAIL making a file: error %lu\n", GetLastError());

        failures++;

        return;
    }

    CloseHandle(h);

    done = false;

    for (int i = 0; i < threads; i++)
        thread[i] = CreateThread(NULL, 0, run, &taken[i], 0, NULL);

    Sleep(milliseconds);

    done = true;

    WaitForMultipleObjects(threads, thread, TRUE, INFINITE);
    DeleteFileW(path);
}

/* ---- a file is asked for its name (virus scanners do that all the time) while others rename, overwrite and delete it ---- */

static wchar_t called[2][MAX_PATH];
static volatile LONG asked;

static DWORD WINAPI ask_for_name(void* arg) {
    taker* t = arg;
    struct { FILE_NAME_INFO i; wchar_t rest[MAX_PATH]; } name;
    DWORD n;

    while (!done && failures < 20) {
        if (t->nr == 0) {
            wchar_t stream[MAX_PATH + 4];
            HANDLE h;

            _snwprintf(stream, MAX_PATH + 4, L"%ls:s", called[0]);

            h = CreateFileW(stream, GENERIC_WRITE, ALL, NULL, OPEN_ALWAYS, 0, NULL);

            if (h != INVALID_HANDLE_VALUE) {
                WriteFile(h, "race", 4, &n, NULL);
                CloseHandle(h);
            }

            h = CreateFileW(called[0], GENERIC_WRITE, ALL, NULL, CREATE_ALWAYS, 0, NULL); /* (the stream goes) */

            if (h != INVALID_HANDLE_VALUE)
                CloseHandle(h);

            continue;
        }

        if (t->nr == 1) {
            MoveFileExW(called[0], called[1], MOVEFILE_REPLACE_EXISTING);
            MoveFileExW(called[1], called[0], MOVEFILE_REPLACE_EXISTING);

            continue;
        }

        if (t->nr == 2) {
            DeleteFileW(called[asked & 1]);
            Sleep(0);

            continue;
        }

        HANDLE h = CreateFileW(called[t->nr & 1], GENERIC_READ, ALL, NULL, OPEN_EXISTING, 0, NULL);

        if (h == INVALID_HANDLE_VALUE)
            continue;

        for (int i = 0; i < 50; i++) {
            size_t length;

            memset(&name, 0, sizeof(name));

            if (!GetFileInformationByHandleEx(h, FileNameInfo, &name, sizeof(name) - sizeof(wchar_t)))
                break; /* (it's deleted) */

            InterlockedIncrement(&asked);

            length = name.i.FileNameLength / sizeof(wchar_t);

            if (!wcsncmp(name.i.FileName, L"\\$Extend\\$Deleted\\", 18))
                break; /* (NTFS' name for it then) */

            /* (without the drive's letter and colon) */
            if ((length != wcslen(called[0] + 2) || memcmp(name.i.FileName, called[0] + 2, name.i.FileNameLength)) &&
                (length != wcslen(called[1] + 2) || memcmp(name.i.FileName, called[1] + 2, name.i.FileNameLength))) {
                printf("FAIL a file's name, while it's renamed: \"%ls\" (%lu bytes)\n", name.i.FileName,
                       name.i.FileNameLength);

                InterlockedIncrement(&failures);

                break;
            }
        }

        CloseHandle(h);
    }

    return 0;
}

static void names_while_renamed(const wchar_t* directory, int threads, DWORD milliseconds) {
    HANDLE thread[MAX_THREADS];

    _snwprintf(called[0], MAX_PATH, L"%ls\\n.tmp", directory);
    _snwprintf(called[1], MAX_PATH, L"%ls\\%0150d.tmp", directory, 0);

    done = false;

    for (int i = 0; i < threads; i++)
        thread[i] = CreateThread(NULL, 0, ask_for_name, &taken[i], 0, NULL);

    Sleep(milliseconds);

    done = true;

    WaitForMultipleObjects(threads, thread, TRUE, INFINITE);
    DeleteFileW(called[0]);
    DeleteFileW(called[1]);
    printf("asked for its name: %ld times\n", asked);

    if (threads > 3 && asked < 1000) {
        printf("FAIL hardly any name was given\n");

        failures++;
    }
}

/* ---- a file that's mapped for a moment, as virus scanners do it, can be cut short and emptied all the same ---- */

static HANDLE is_mapped;

static DWORD WINAPI map_it(void* arg) {
    HANDLE h = CreateFileW(path, GENERIC_READ, ALL, NULL, OPEN_EXISTING, 0, NULL);
    HANDLE section = CreateFileMappingW(h, NULL, PAGE_READONLY, 0, 0, NULL);
    volatile char* view = section ? MapViewOfFile(section, FILE_MAP_READ, 0, 0, 0) : NULL;

    if (!view || view[0] != 'r') {
        printf("FAIL mapping a file: error %lu\n", GetLastError());
        InterlockedIncrement(&failures);
    }

    SetEvent(is_mapped);
    Sleep((DWORD)(uintptr_t)arg);

    if (view)
        UnmapViewOfFile((const void*)view);

    if (section)
        CloseHandle(section);

    CloseHandle(h);

    return 0;
}

static void mapped_for(DWORD milliseconds, bool can_be_cut) {
    static char block[65536];
    static const char* const how[] = { "cutting short", "setting the allocation of", "overwriting" };

    memset(block, 'r', sizeof(block));

    for (int i = 0; i < 3; i++) {
        FILE_END_OF_FILE_INFO end = { .EndOfFile.QuadPart = 4096 };
        FILE_ALLOCATION_INFO allocation = { .AllocationSize.QuadPart = 4096 };
        LARGE_INTEGER size = { 0 };
        DWORD n, error = 0;
        BOOL done_it;
        HANDLE h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, ALL, NULL, CREATE_ALWAYS, 0,
                               NULL), mapper, again = NULL;

        if (h == INVALID_HANDLE_VALUE || !WriteFile(h, block, sizeof(block), &n, NULL)) {
            printf("FAIL making a file to map: error %lu\n", GetLastError());

            failures++;

            return;
        }

        mapper = CreateThread(NULL, 0, map_it, (void*)(uintptr_t)milliseconds, 0, NULL);

        WaitForSingleObject(is_mapped, INFINITE);

        if (i == 0)
            done_it = SetFileInformationByHandle(h, FileEndOfFileInfo, &end, sizeof(end));
        else if (i == 1)
            done_it = SetFileInformationByHandle(h, FileAllocationInfo, &allocation, sizeof(allocation));
        else {
            again = CreateFileW(path, GENERIC_WRITE, ALL, NULL, CREATE_ALWAYS, 0, NULL);
            done_it = again != INVALID_HANDLE_VALUE;
        }

        if (!done_it)
            error = GetLastError();

        GetFileSizeEx(h, &size);

        if (!done_it != !can_be_cut || size.QuadPart != (!can_be_cut ? (LONGLONG)sizeof(block) : i == 2 ? 0 : 4096)) {
            printf("FAIL %s a file that's mapped for %lu ms: error %lu, its size is %lld\n", how[i], milliseconds,
                   error, size.QuadPart);

            failures++;
        }

        WaitForSingleObject(mapper, INFINITE);
        CloseHandle(mapper);

        if (again && done_it)
            CloseHandle(again);

        CloseHandle(h);
    }

    DeleteFileW(path);
}

int wmain(int argc, wchar_t** argv) {
    HANDLE thread[MAX_THREADS];
    uint64_t rounds[KINDS] = { 0 }, nobody[KINDS] = { 0 };
    int threads = argc == 4 ? _wtoi(argv[2]) : 0;
    DWORD ms = argc == 4 ? _wtoi(argv[3]) * 1000 : 0, can = 0;
    wchar_t system[32] = L"";
    ULONGLONG end = GetTickCount64() + ms / 2;

    setvbuf(stdout, NULL, _IONBF, 0);

    if (threads < 2 || threads > MAX_THREADS) {
        printf("usage: race <directory> <threads> <seconds>\n");

        return 2;
    }

    CreateDirectoryW(argv[1], NULL);
    GetVolumePathNameW(argv[1], path, MAX_PATH);

    if (!GetVolumeInformationW(path, NULL, 0, NULL, NULL, &can, system, 32)) {
        printf("FAIL asking for the file system's abilities: error %lu\n", GetLastError());

        return 1;
    }

    InitializeSynchronizationBarrier(&start, threads + 1, -1);
    InitializeSynchronizationBarrier(&opened, threads + 1, -1);
    InitializeSynchronizationBarrier(&closed, threads + 1, -1);

    for (int i = 0; i < threads; i++) {
        taken[i].nr = i;
        thread[i] = CreateThread(NULL, 0, take, &taken[i], 0, NULL);
    }

    for (unsigned r = 0; GetTickCount64() < end && failures < 20; r++) {
        wchar_t name[40];

        now = r % KINDS;

        if ((kind[now].stream && !(can & FILE_NAMED_STREAMS)) ||
            (kind[now].linked && !(can & FILE_SUPPORTS_HARD_LINKS)))
            continue;

        _snwprintf(name, 40, L"Name %u.tmp", r);
        _snwprintf(path, MAX_PATH, L"%ls\\%ls", argv[1], name);
        _snwprintf(capitals, MAX_PATH, L"%ls\\NAME %u.TMP", argv[1], r);
        _snwprintf(other, MAX_PATH, L"%ls\\Link %u.tmp", argv[1], r);
        _snwprintf(stream, MAX_PATH + 10, L"%ls:stream", path);

        if ((kind[now].exists && !make_file(path)) || (kind[now].linked && !CreateHardLinkW(other, path, NULL))) {
            fail("making the file: error %lu", GetLastError());

            break;
        }

        EnterSynchronizationBarrier(&start, 0);
        EnterSynchronizationBarrier(&opened, 0);
        check(argv[1], name, threads, &nobody[now]);
        EnterSynchronizationBarrier(&closed, 0);
        EnterSynchronizationBarrier(&start, 0);

        rounds[now]++;

        if (!remove_name(path) || (kind[now].linked && !remove_name(other)))
            fail("deleting it: error %lu", GetLastError());

        if (GetFileAttributesW(path) != INVALID_FILE_ATTRIBUTES)
            fail("it's still there after it was deleted");

        DeleteFileW(path);
    }

    done = true;

    EnterSynchronizationBarrier(&start, 0);
    WaitForMultipleObjects(threads, thread, TRUE, INFINITE);
    _snwprintf(path, MAX_PATH, L"%ls\\all.tmp", argv[1]);
    all_at_once(threads, ms / 4);
    what_is_written_stays(threads, ms / 8, own_page);
    what_is_written_stays(threads, ms / 8, cut_short);
    printf("written and closed: %ld times; cut short: %ld times\n", written, cut);
    names_while_renamed(argv[1], threads, ms / 8);

    is_mapped = CreateEventW(NULL, FALSE, FALSE, NULL);

    if (wcscmp(system, L"NTFS")) /* (which refuses it at once) */
        mapped_for(30, true);

    mapped_for(2000, false);

    for (int i = 0; i < KINDS; i++) {
        printf("%s: %llu times", kind[i].what, (unsigned long long)rounds[i]);

        if (nobody[i])
            printf(" (%llu times by nobody)", (unsigned long long)nobody[i]);

        printf("\n");

        /* a scanner is no excuse for every time */
        if (rounds[i] > 20 && nobody[i] > rounds[i] / 2) {
            now = i;

            fail("hardly anybody gets it");
        }
    }

    if (failures)
        return 1;

    printf("RACE_OK\n");

    return 0;
}
