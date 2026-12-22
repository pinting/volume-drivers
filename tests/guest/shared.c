/* SPDX-License-Identifier: LGPL-2.1-or-later
 * Copyright (C) 2026 Dénes Tornyi */

/* Several writers on one file, as real programs have them (tests F27 and F28).
 *
 *   shared records <file> <threads> <seconds> <seed>
 *       Threads that write and read back records of their own in one file. The records are 700
 *       bytes, so that each page and sector is shared by several threads, and go through cached and
 *       write-through handles and a mapped view, while the file grows; a second kind, 4 KiB blocks
 *       further on, is written unbuffered. At the end, everything is read again through new handles.
 *       Prints SHARED_OK.
 *
 *   shared sqlite <database> <processes> <seconds> <wal|delete|truncate>
 *       Processes that insert into one SQLite database (Windows' own winsqlite3.dll) and count what
 *       they were told is committed. At the end the database has to be sound and to hold that much.
 *       Prints SQLITE_OK.
 *
 * Exit code 0 means success; anything else is a failure, explained on stdout.
 */

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

/* ---- records ---- */

#define REC 700u                        /* a cached record */
#define NREC 12000u                     /* 8.4 MB of them */
#define VIEW (1u << 20)                 /* mapped, and the size at first */
#define BLK 4096u
#define BLK_BASE (16u << 20)
#define NBLK 2000u
#define MAX_THREADS 32

typedef struct {
    uint32_t magic, kind, index, version;
} head_t;

typedef struct {
    const wchar_t* path;
    uint32_t id, threads, seconds;
    uint64_t rng, ops;
    uint8_t* view;
    uint16_t* rec_version;              /* by index; each entry has one owner */
    uint16_t* blk_version;
    char fail[300];
} thread_t;

static volatile LONG stop;

static uint32_t rnd(uint64_t* x) {
    *x ^= *x >> 12;
    *x ^= *x << 25;
    *x ^= *x >> 27;
    return (uint32_t)((*x * 2685821657736338717ULL) >> 32);
}

static void make(uint8_t* buf, uint32_t len, uint32_t kind, uint32_t index, uint32_t version) {
    head_t h = { 0x53484152, kind, index, version };

    if (!version) {                     /* never written: a hole, or not there at all */
        memset(buf, 0, len);
        return;
    }
    memcpy(buf, &h, sizeof(h));
    for (uint32_t i = sizeof(h); i < len; i++)
        buf[i] = (uint8_t)(index * 31 + version * 17 + i);
}

static bool pio(HANDLE h, bool write, uint64_t off, void* buf, uint32_t len, uint32_t* got) {
    OVERLAPPED o = { .Offset = (DWORD)off, .OffsetHigh = (DWORD)(off >> 32) };
    DWORD n = 0;
    BOOL ok = write ? WriteFile(h, buf, len, &n, &o) : ReadFile(h, buf, len, &n, &o);

    if (!ok && !write && GetLastError() == ERROR_HANDLE_EOF)
        ok = TRUE;
    *got = n;
    return ok;
}

/* what a record reads as now, against what its owner wrote last */
static bool check(thread_t* t, HANDLE h, const char* how, uint64_t off, uint32_t len, uint32_t kind, uint32_t index, uint32_t version, uint8_t* buf) {
    uint8_t want[BLK];
    uint32_t n;

    make(want, len, kind, index, version);
    if (!h)
        memcpy(buf, t->view + off, len);
    else {
        if (!pio(h, false, off, buf, len, &n)) {
            snprintf(t->fail, sizeof(t->fail), "reading (%s) at %llu: error %lu", how, (unsigned long long)off, GetLastError());
            return false;
        }
        if (n < len) {
            if (version) {
                snprintf(t->fail, sizeof(t->fail), "reading (%s) at %llu: %u bytes of %u, the file ends too early", how, (unsigned long long)off, n, len);
                return false;
            }
            memset(buf + n, 0, len - n);
        }
    }
    for (uint32_t i = 0; i < len; i++)
        if (buf[i] != want[i]) {
            head_t* g = (head_t*)buf;

            snprintf(t->fail, sizeof(t->fail), "%s read of %s %u at %llu differs at +%u: %02x, not %02x (version %u; its head says %08x %u %u %u)",
                     how, kind ? "block" : "record", index, (unsigned long long)off, i, buf[i], want[i], version, g->magic, g->kind, g->index, g->version);
            return false;
        }
    return true;
}

static DWORD WINAPI records_thread(void* arg) {
    thread_t* t = arg;
    const DWORD share = FILE_SHARE_READ | FILE_SHARE_WRITE, rw = GENERIC_READ | GENERIC_WRITE;
    HANDLE h[3];
    static const char* const how[] = { "cached", "write-through", "unbuffered", "mapped" };
    uint8_t* buf = VirtualAlloc(NULL, BLK, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    h[0] = CreateFileW(t->path, rw, share, NULL, OPEN_EXISTING, 0, NULL);
    h[1] = CreateFileW(t->path, rw, share, NULL, OPEN_EXISTING, FILE_FLAG_WRITE_THROUGH, NULL);
    h[2] = CreateFileW(t->path, rw, share, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);
    if (h[0] == INVALID_HANDLE_VALUE || h[1] == INVALID_HANDLE_VALUE || h[2] == INVALID_HANDLE_VALUE) {
        snprintf(t->fail, sizeof(t->fail), "opening: error %lu", GetLastError());
        InterlockedExchange(&stop, 1);
        return 1;
    }
    while (!stop) {
        uint32_t dice = rnd(&t->rng) % 100, n;
        bool blk = dice >= 85;
        /* the file grows as it goes: the later the higher */
        uint32_t limit = (uint32_t)min(blk ? NBLK : NREC, 1600 + t->ops * t->threads / 16);
        uint32_t index = rnd(&t->rng) % (limit / t->threads) * t->threads + t->id;
        uint32_t len = blk ? BLK : REC;
        uint64_t off = blk ? BLK_BASE + (uint64_t)index * BLK : (uint64_t)index * REC;
        uint16_t* version = blk ? &t->blk_version[index] : &t->rec_version[index];
        bool mappable = !blk && off + len <= VIEW;
        int w = blk ? 2 : dice < 5 ? 1 : dice < 30 && mappable ? 3 : 0;
        int r = blk ? 2 : dice % 3 == 0 && mappable ? 3 : 0;

        t->ops++;
        if (dice % 4) {
            make(buf, len, blk, index, *version + 1);
            if (w == 3)
                memcpy(t->view + off, buf, len);
            else if (!pio(h[w], true, off, buf, len, &n) || n != len) {
                snprintf(t->fail, sizeof(t->fail), "writing (%s) at %llu: error %lu", how[w], (unsigned long long)off, GetLastError());
                break;
            }
            ++*version;
        }
        if (!check(t, r == 3 ? NULL : h[r], how[r], off, len, blk, index, *version, buf))
            break;
    }
    if (t->fail[0])
        InterlockedExchange(&stop, 1);
    for (int i = 0; i < 3; i++)
        CloseHandle(h[i]);
    return 0;
}

static int do_records(const wchar_t* path, uint32_t threads, uint32_t seconds, uint64_t seed) {
    static thread_t t[MAX_THREADS];
    static uint16_t rec_version[NREC], blk_version[NBLK];
    HANDLE hs[MAX_THREADS], h, map;
    LARGE_INTEGER size = { .QuadPart = VIEW };
    uint8_t* view;
    uint8_t buf[BLK];
    uint64_t ops = 0;
    int bad = 0;

    if (!threads || threads > MAX_THREADS)
        return 2;
    h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, CREATE_ALWAYS, 0, NULL);
    if (h == INVALID_HANDLE_VALUE || !SetFilePointerEx(h, size, NULL, FILE_BEGIN) || !SetEndOfFile(h) ||
        !(map = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL)) || !(view = MapViewOfFile(map, FILE_MAP_WRITE | FILE_MAP_READ, 0, 0, VIEW))) {
        printf("FAIL making the file: error %lu\n", GetLastError());
        return 1;
    }
    for (uint32_t i = 0; i < threads; i++) {
        t[i] = (thread_t){ .path = path, .id = i, .threads = threads, .rng = (seed + 1) * 0x9E3779B97F4A7C15ULL + i * 77 + 1, .view = view,
                           .rec_version = rec_version, .blk_version = blk_version };
        hs[i] = CreateThread(NULL, 0, records_thread, &t[i], 0, NULL);
    }
    WaitForMultipleObjects(threads, hs, TRUE, seconds * 1000);
    InterlockedExchange(&stop, 1);
    WaitForMultipleObjects(threads, hs, TRUE, INFINITE);
    UnmapViewOfFile(view);
    CloseHandle(map);
    CloseHandle(h);
    for (uint32_t i = 0; i < threads; i++) {
        ops += t[i].ops;
        if (t[i].fail[0]) {
            printf("FAIL thread %u: %s\n", i, t[i].fail);
            bad = 1;
        }
    }
    if (bad)
        return 1;
    h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
    for (uint32_t i = 0; i < NREC && !bad; i++)
        bad = !check(&t[0], h, "last", (uint64_t)i * REC, REC, 0, i, rec_version[i], buf);
    for (uint32_t i = 0; i < NBLK && !bad; i++)
        bad = !check(&t[0], h, "last", BLK_BASE + (uint64_t)i * BLK, BLK, 1, i, blk_version[i], buf);
    CloseHandle(h);
    if (bad) {
        printf("FAIL %s\n", t[0].fail);
        return 1;
    }
    printf("SHARED_OK %llu operations\n", (unsigned long long)ops);
    return 0;
}

/* ---- SQLite ---- */

typedef struct sqlite3 sqlite3;
typedef int (*row_t)(void*, int, char**, char**);
static int (*db_open)(const char*, sqlite3**);
static int (*db_exec)(sqlite3*, const char*, row_t, void*, char**);
static int (*db_timeout)(sqlite3*, int);
static int (*db_close)(sqlite3*);
static const char* (*db_error)(sqlite3*);

static bool load_sqlite(void) {
    HMODULE m = LoadLibraryW(L"winsqlite3.dll");

    if (!m)
        return false;
    db_open = (void*)GetProcAddress(m, "sqlite3_open");
    db_exec = (void*)GetProcAddress(m, "sqlite3_exec");
    db_timeout = (void*)GetProcAddress(m, "sqlite3_busy_timeout");
    db_close = (void*)GetProcAddress(m, "sqlite3_close");
    db_error = (void*)GetProcAddress(m, "sqlite3_errmsg");
    return db_open && db_exec && db_timeout && db_close && db_error;
}

static int first_column(void* out, int n, char** values, char** names) {
    if (n > 0 && values[0] && !*(char*)out)
        snprintf(out, 200, "%s", values[0]);
    return 0;
}

static sqlite3* open_db(const wchar_t* path) {
    char utf8[1000];
    sqlite3* db = NULL;

    WideCharToMultiByte(CP_UTF8, 0, path, -1, utf8, sizeof(utf8), NULL, NULL);
    if (!load_sqlite()) {
        printf("FAIL winsqlite3.dll can't be used\n");
        return NULL;
    }
    if (db_open(utf8, &db)) {
        printf("FAIL opening the database: %s\n", db ? db_error(db) : "no memory");
        return NULL;
    }
    db_timeout(db, 60000);
    return db;
}

static bool sql(sqlite3* db, const char* text, char* out) {
    if (out)
        *out = 0;
    if (db_exec(db, text, out ? first_column : NULL, out, NULL)) {
        printf("FAIL %s: %s\n", text, db_error(db));
        return false;
    }
    return true;
}

#define KEPT 300                        /* rows that each process leaves in the table */

/* exit code: the transactions committed; -1 after a failure */
static int sqlite_worker(const wchar_t* path, uint32_t id, uint32_t seconds) {
    sqlite3* db = open_db(path);
    ULONGLONG end = GetTickCount64() + seconds * 1000ULL;
    int n = 0;

    if (!db)
        return -1;
    for (; GetTickCount64() < end; n++) {
        char text[300];

        snprintf(text, sizeof(text), "BEGIN IMMEDIATE; INSERT INTO t VALUES(%u, %d, randomblob(%d)); DELETE FROM t WHERE p = %u AND n <= %d; UPDATE total SET n = n + 1; %s COMMIT",
                 id, n, 50 + n * 37 % 6000, id, n - KEPT, n % 5 == 4 ? "DELETE FROM junk; INSERT INTO junk SELECT randomblob(3000) FROM t LIMIT 20;" : "");
        if (!sql(db, text, NULL))
            return -1;
        if (n % 50 == 49 && (!sql(db, "PRAGMA quick_check", text) || strcmp(text, "ok"))) {
            printf("FAIL process %u: quick_check says %s\n", id, text);
            return -1;
        }
    }
    db_close(db);
    return n;
}

static int do_sqlite(const wchar_t* path, uint32_t processes, uint32_t seconds, const wchar_t* mode) {
    PROCESS_INFORMATION p[MAX_THREADS];
    wchar_t self[MAX_PATH], cmd[2000];
    char text[300], got[200];
    long long total = 0, rows = 0;
    int bad = 0;
    sqlite3* db;

    if (!processes || processes > MAX_THREADS || !(db = open_db(path)))
        return 1;
    snprintf(text, sizeof(text), "PRAGMA journal_mode=%ls", mode);
    if (!sql(db, text, got))
        return 1;
    if (_stricmp(got, !wcscmp(mode, L"wal") ? "wal" : !wcscmp(mode, L"truncate") ? "truncate" : "delete")) {
        printf("FAIL journal_mode is %s\n", got);
        return 1;
    }
    if (!sql(db, "CREATE TABLE t(p, n, b); CREATE UNIQUE INDEX i ON t(p, n); CREATE TABLE junk(b); CREATE TABLE total(n); INSERT INTO total VALUES(0)", NULL))
        return 1;
    db_close(db);

    GetModuleFileNameW(NULL, self, MAX_PATH);
    for (uint32_t i = 0; i < processes; i++) {
        STARTUPINFOW si = { .cb = sizeof(si), .dwFlags = STARTF_USESTDHANDLES, .hStdOutput = GetStdHandle(STD_OUTPUT_HANDLE), .hStdError = GetStdHandle(STD_ERROR_HANDLE) };

        SetHandleInformation(si.hStdOutput, HANDLE_FLAG_INHERIT, HANDLE_FLAG_INHERIT);
        _snwprintf(cmd, 2000, L"\"%s\" sqlite-worker \"%s\" %u %u", self, path, i, seconds);
        if (!CreateProcessW(NULL, cmd, NULL, NULL, TRUE, 0, NULL, NULL, &si, &p[i])) {
            printf("FAIL starting a process: error %lu\n", GetLastError());
            return 1;
        }
    }
    for (uint32_t i = 0; i < processes; i++) {
        DWORD code = 1;

        WaitForSingleObject(p[i].hProcess, INFINITE);
        GetExitCodeProcess(p[i].hProcess, &code);
        if ((int)code < 0) {
            printf("FAIL process %u: %08lx\n", i, code);
            bad = 1;
        } else
            total += code, rows += min(code, KEPT);
    }
    if (bad || !(db = open_db(path)))
        return 1;
    snprintf(text, sizeof(text), "%lld", total);
    if (!sql(db, "PRAGMA integrity_check", got) || strcmp(got, "ok")) {
        printf("FAIL integrity_check says %s\n", got);
        bad = 1;
    }
    if (!sql(db, "SELECT n FROM total", got) || strcmp(got, text)) {
        printf("FAIL %s transactions were committed, the database counted %s\n", text, got);
        bad = 1;
    }
    if (!sql(db, "SELECT count(*) FROM t", got) || _atoi64(got) != rows) {
        printf("FAIL %lld rows were left, there are %s\n", rows, got);
        bad = 1;
    }
    db_close(db);
    if (bad)
        return 1;
    printf("SQLITE_OK %s transactions\n", text);
    return 0;
}

int wmain(int argc, wchar_t** argv) {
    setvbuf(stdout, NULL, _IONBF, 0);

    if (argc == 6 && !wcscmp(argv[1], L"records"))
        return do_records(argv[2], wcstoul(argv[3], NULL, 10), wcstoul(argv[4], NULL, 10), _wcstoui64(argv[5], NULL, 10));
    if (argc == 6 && !wcscmp(argv[1], L"sqlite"))
        return do_sqlite(argv[2], wcstoul(argv[3], NULL, 10), wcstoul(argv[4], NULL, 10), argv[5]);
    if (argc == 5 && !wcscmp(argv[1], L"sqlite-worker"))
        return sqlite_worker(argv[2], wcstoul(argv[3], NULL, 10), wcstoul(argv[4], NULL, 10));

    printf("usage: see the comment at the top of shared.c\n");
    return 2;
}
