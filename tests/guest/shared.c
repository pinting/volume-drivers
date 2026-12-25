/* SPDX-License-Identifier: LGPL-2.1-or-later
 * Copyright (C) 2026 Dénes Tornyi */

/* Files used by several threads or programs at once, as real ones do (tests F27, F28, F31, F32, F36, F40 and F41).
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
 *   shared sqlite-ack <database> <wal|truncate|delete> <file>
 *       One process that inserts into a new database until it's killed, and writes to <file> how many
 *       transactions it was told are committed (F40).
 *
 *   shared sqlite-check <database> <transactions>
 *       Such a database, after a power cut: it has to be sound, and to hold at least that many. Prints SQLITE_OK.
 *
 *   shared mapped <directory>
 *       A mapped file is deleted, or replaced by a rename, and other files take the free space: the
 *       view still has the file's data (F31). Prints what each step did, and MAPPED_DONE.
 *
 *   shared pages <directory> <seconds> <seed>
 *       What a database does to its file and a virtual machine to its disk: some 4 KiB pages here and there are
 *       written, then the file is flushed, again and again, in files that also grow and shrink (F36). Every page is
 *       checked at the end. Prints PAGES_OK.
 *
 *   shared slow <directory> <MiB>
 *       A big file is written to a slow disk, through the cache, while another program uses small files on the same
 *       volume (F41). Everything is checked at the end. Prints how long the small things took, and SLOW_OK.
 *
 *   shared readers <directory> <files> <threads> <seconds>
 *       Threads that open, read and close files <directory>\f<number>, whatever happens to them (F32).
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
static bool check(thread_t* t, HANDLE h, const char* how, uint64_t off, uint32_t len, uint32_t kind, uint32_t index,
                  uint32_t version, uint8_t* buf) {
    uint8_t want[BLK];
    uint32_t n;

    make(want, len, kind, index, version);

    if (!h)
        memcpy(buf, t->view + off, len);
    else {
        if (!pio(h, false, off, buf, len, &n)) {
            snprintf(t->fail, sizeof(t->fail), "reading (%s) at %llu: error %lu", how, (unsigned long long)off,
                     GetLastError());

            return false;
        }

        if (n < len) {
            if (version) {
                snprintf(t->fail, sizeof(t->fail), "reading (%s) at %llu: %u bytes of %u, the file ends too early", how,
                         (unsigned long long)off, n, len);

                return false;
            }

            memset(buf + n, 0, len - n);
        }
    }

    for (uint32_t i = 0; i < len; i++)
        if (buf[i] != want[i]) {
            head_t* g = (head_t*)buf;

            snprintf(t->fail, sizeof(t->fail),
                     "%s read of %s %u at %llu differs at +%u: %02x, not %02x (version %u; its head says %08x %u %u %u)", how, kind ? "block" : "record", index, (unsigned long long)off, i, buf[i], want[i], version, g->magic, g->kind, g->index, g->version);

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
                snprintf(t->fail, sizeof(t->fail), "writing (%s) at %llu: error %lu", how[w], (unsigned long long)off,
                         GetLastError());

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

    h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, CREATE_ALWAYS, 0,
                    NULL);

    if (h == INVALID_HANDLE_VALUE || !SetFilePointerEx(h, size, NULL, FILE_BEGIN) || !SetEndOfFile(h) ||
        !(map = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL)) ||
        !(view = MapViewOfFile(map, FILE_MAP_WRITE | FILE_MAP_READ, 0, 0, VIEW))) {
        printf("FAIL making the file: error %lu\n", GetLastError());

        return 1;
    }

    for (uint32_t i = 0; i < threads; i++) {
        t[i] = (thread_t){ .path = path, .id = i, .threads = threads,
                           .rng = (seed + 1) * 0x9E3779B97F4A7C15ULL + i * 77 + 1, .view = view,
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
static int (*db_code)(sqlite3*);
static int (*db_windows_error)(sqlite3*);

static bool load_sqlite(void) {
    HMODULE m = LoadLibraryW(L"winsqlite3.dll");

    if (!m)
        return false;

    db_open = (void*)GetProcAddress(m, "sqlite3_open");
    db_exec = (void*)GetProcAddress(m, "sqlite3_exec");
    db_timeout = (void*)GetProcAddress(m, "sqlite3_busy_timeout");
    db_close = (void*)GetProcAddress(m, "sqlite3_close");
    db_error = (void*)GetProcAddress(m, "sqlite3_errmsg");
    db_code = (void*)GetProcAddress(m, "sqlite3_extended_errcode");
    db_windows_error = (void*)GetProcAddress(m, "sqlite3_system_errno");

    return db_open && db_exec && db_timeout && db_close && db_error && db_code && db_windows_error;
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
        SYSTEMTIME t;

        GetSystemTime(&t);
        printf("FAIL %s: %s (SQLite's error %d, Windows' %d) at %02d:%02d:%02d.%03d\n", text, db_error(db), db_code(db),
               db_windows_error(db), t.wHour, t.wMinute, t.wSecond, t.wMilliseconds);

        return false;
    }

    return true;
}

#define KEPT 300                        /* rows that each process leaves in the table */

static bool transaction(sqlite3* db, uint32_t id, int n) {
    char text[300];

    snprintf(text, sizeof(text),
             "BEGIN IMMEDIATE; INSERT INTO t VALUES(%u, %d, randomblob(%d)); DELETE FROM t WHERE p = %u AND n <= %d; UPDATE total SET n = n + 1; %s COMMIT", id, n, 50 + n * 37 % 6000, id, n - KEPT, n % 5 == 4 ? "DELETE FROM junk; INSERT INTO junk SELECT randomblob(3000) FROM t LIMIT 20;" : "");

    return sql(db, text, NULL);
}

/* a new database with its tables, in that journal mode */
static sqlite3* new_db(const wchar_t* path, const wchar_t* mode) {
    char text[300], got[200];
    sqlite3* db = open_db(path);

    if (!db)
        return NULL;

    snprintf(text, sizeof(text), "PRAGMA journal_mode=%ls", mode);

    if (!sql(db, text, got))
        return NULL;

    if (_stricmp(got, !wcscmp(mode, L"wal") ? "wal" : !wcscmp(mode, L"truncate") ? "truncate" : "delete")) {
        printf("FAIL journal_mode is %s\n", got);

        return NULL;
    }

    if (!sql(db,
             "CREATE TABLE t(p, n, b); CREATE UNIQUE INDEX i ON t(p, n); CREATE TABLE junk(b); CREATE TABLE total(n); INSERT INTO total VALUES(0)", NULL))
        return NULL;

    return db;
}

/* exit code: the transactions committed; -1 after a failure */
static int sqlite_worker(const wchar_t* path, uint32_t id, uint32_t seconds) {
    sqlite3* db = open_db(path);
    ULONGLONG end = GetTickCount64() + seconds * 1000ULL;
    int n = 0;

    if (!db)
        return -1;

    for (; GetTickCount64() < end; n++) {
        char text[300];

        if (!transaction(db, id, n))
            return -1;

        if (n % 50 == 49 && (!sql(db, "PRAGMA quick_check", text) || strcmp(text, "ok"))) {
            printf("FAIL process %u: quick_check says %s\n", id, text);

            return -1;
        }
    }

    db_close(db);

    return n;
}

static int sqlite_ack(const wchar_t* path, const wchar_t* mode, const wchar_t* ack) {
    HANDLE h = CreateFileW(ack, GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS, 0, NULL);
    sqlite3* db = new_db(path, mode);

    if (h == INVALID_HANDLE_VALUE || !db)
        return 1;

    for (int n = 0;; n++) {
        char text[20];
        uint32_t got;

        if (!transaction(db, 0, n))
            return 1;

        snprintf(text, sizeof(text), "%10d", n + 1);

        if (!pio(h, true, 0, text, 10, &got)) {
            printf("FAIL writing the count: error %lu\n", GetLastError());

            return 1;
        }
    }
}

static int sqlite_check(const wchar_t* path, int least) {
    sqlite3* db = open_db(path);
    char got[200];
    int n;

    if (!db || !sql(db, "PRAGMA integrity_check", got))
        return 1;

    if (strcmp(got, "ok")) {
        printf("FAIL integrity_check says %s\n", got);

        return 1;
    }

    if (!sql(db, "SELECT n FROM total", got))
        return 1;

    n = atoi(got);

    if (n < least) {
        printf("FAIL %d transactions were committed, the database has %d\n", least, n);

        return 1;
    }

    if (!sql(db, "SELECT count(*) || ' ' || max(n) FROM t", got))
        return 1;

    if (atoi(got) != min(n, KEPT) || atoi(strchr(got, ' ')) != n - 1) {
        printf("FAIL %d transactions, but the rows are: %s\n", n, got);

        return 1;
    }

    db_close(db);
    printf("SQLITE_OK %d transactions, %d were told\n", n, least);

    return 0;
}

static int do_sqlite(const wchar_t* path, uint32_t processes, uint32_t seconds, const wchar_t* mode) {
    PROCESS_INFORMATION p[MAX_THREADS];
    wchar_t self[MAX_PATH], cmd[2000];
    char text[300], got[200];
    long long total = 0, rows = 0;
    int bad = 0;
    sqlite3* db;

    if (!processes || processes > MAX_THREADS || !(db = new_db(path, mode)))
        return 1;

    db_close(db);

    GetModuleFileNameW(NULL, self, MAX_PATH);

    for (uint32_t i = 0; i < processes; i++) {
        STARTUPINFOW si = { .cb = sizeof(si), .dwFlags = STARTF_USESTDHANDLES,
                            .hStdOutput = GetStdHandle(STD_OUTPUT_HANDLE),
                            .hStdError = GetStdHandle(STD_ERROR_HANDLE) };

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

/* ---- mapped files ---- */

#define MAPPED (32u << 20)

static void pattern(uint32_t* p, uint32_t seed) {
    uint64_t x = seed * 0x9E3779B97F4A7C15ULL + 1;

    for (uint32_t i = 0; i < MAPPED / 4; i++)
        p[i] = rnd(&x);
}

static bool put_file(const wchar_t* path, uint32_t* buf, uint32_t seed) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING, NULL);
    DWORD n = 0;
    bool ok;

    pattern(buf, seed);

    ok = h != INVALID_HANDLE_VALUE && WriteFile(h, buf, MAPPED, &n, NULL) && n == MAPPED && FlushFileBuffers(h);

    if (!ok)
        printf("writing %ls: error %lu\n", path, GetLastError());

    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);

    return ok;
}

/* the changes made through the view, on top of the file's pattern */
static void change(uint32_t* p) {
    for (uint32_t i = 0; i < MAPPED / 4; i += 8192)
        p[i] = 0xabcd0000 + i / 8192;
}

static int mapped_files(const wchar_t* dir) {
    static const char* const step[] = { "delete", "replace", "delete, handle open" };
    uint32_t* want = VirtualAlloc(NULL, MAPPED, MEM_COMMIT, PAGE_READWRITE);
    uint32_t* got = VirtualAlloc(NULL, MAPPED, MEM_COMMIT, PAGE_READWRITE);
    wchar_t file[MAX_PATH], other[MAX_PATH];

    if (!want || !got)
        return 1;

    for (uint32_t t = 0; t < 3; t++) {
        uint32_t bad = 0, spoilt = 0;
        HANDLE h, m;
        uint32_t* view;
        BOOL ok;
        DWORD err;

        swprintf(file, MAX_PATH, L"%ls\\mapped%u", dir, t);
        swprintf(other, MAX_PATH, L"%ls\\new%u", dir, t);

        if (!put_file(file, want, t) || (t == 1 && !put_file(other, want, 50)))
            return 1;

        h = CreateFileW(file, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
                        NULL, OPEN_EXISTING, 0, NULL);

        m = h == INVALID_HANDLE_VALUE ? NULL : CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL);
        view = m ? MapViewOfFile(m, FILE_MAP_WRITE, 0, 0, 0) : NULL;

        if (!view) {
            printf("mapping: error %lu\n", GetLastError());

            return 1;
        }

        CloseHandle(m);

        if (t < 2)
            CloseHandle(h);

        change(view);

        ok = t == 1 ? MoveFileExW(other, file, MOVEFILE_REPLACE_EXISTING) : DeleteFileW(file);
        err = ok ? 0 : GetLastError();

        for (uint32_t k = 0; k < 6; k++) {
            swprintf(other, MAX_PATH, L"%ls\\other%u", dir, k);

            if (!put_file(other, want, 100 + 10 * t + k))
                return 1;
        }

        /* written out and out of our working set: what isn't cached any more is read again */
        FlushViewOfFile(view, 0);
        SetProcessWorkingSetSize(GetCurrentProcess(), (SIZE_T)-1, (SIZE_T)-1);
        pattern(want, t);
        change(want);

        for (uint32_t i = 0; i < MAPPED; i += 4096)
            bad += memcmp((uint8_t*)view + i, (uint8_t*)want + i, 4096) != 0;

        UnmapViewOfFile(view);

        if (t == 2)
            CloseHandle(h);

        for (uint32_t k = 0; k < 6; k++) {
            DWORD n = 0;
            HANDLE o;

            swprintf(other, MAX_PATH, L"%ls\\other%u", dir, k);

            o = CreateFileW(other, GENERIC_READ, 0, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);

            pattern(want, 100 + 10 * t + k);

            spoilt += o == INVALID_HANDLE_VALUE || !ReadFile(o, got, MAPPED, &n, NULL) ||
                memcmp(got, want, MAPPED) != 0;

            CloseHandle(o);
            DeleteFileW(other);
        }

        if (t == 1)
            DeleteFileW(file);

        printf("%s: error %lu, %u of %u pages of the view wrong, %u other files wrong\n", step[t], err, bad,
               MAPPED / 4096, spoilt);
    }

    printf("MAPPED_DONE\n");

    return 0;
}

/* ---- readers ---- */

typedef struct {
    const wchar_t* dir;
    uint32_t files, seconds;
    uint64_t rng;
    bool eager;
} reader_t;

static DWORD WINAPI reader(void* arg) {
    reader_t* r = arg;
    ULONGLONG end = GetTickCount64() + r->seconds * 1000ULL;
    void* buf = VirtualAlloc(NULL, 4096, MEM_COMMIT, PAGE_READWRITE);     /* (aligned) */

    if (!buf)
        return 1;

    while (GetTickCount64() < end) {
        HANDLE h[24], raw = INVALID_HANDLE_VALUE;
        uint32_t n = 0;
        DWORD got;

        for (uint32_t i = 0; i < 24; i++) {
            wchar_t path[MAX_PATH];

            swprintf(path, MAX_PATH, L"%ls\\f%u", r->dir, rnd(&r->rng) % r->files);

            h[n] = CreateFileW(path, GENERIC_READ, 7, NULL, OPEN_EXISTING, 0, NULL);

            if (h[n] == INVALID_HANDLE_VALUE)
                continue;

            if (++n == 1)
                raw = CreateFileW(path, GENERIC_READ, 7, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);
        }

        /* The odd threads read at once. The others wait until the disk goes: the first cached reads
         * of these files, and maybe of the volume, then come while it's being removed. */
        if (!r->eager && raw != INVALID_HANDLE_VALUE)
            while (GetTickCount64() < end && ReadFile(raw, buf, 4096, &got, &(OVERLAPPED){ 0 }))
                Sleep(1);

        for (uint32_t i = 0; i < n; i++) {
            ReadFile(h[i], buf, 4096, &got, NULL);
            CloseHandle(h[i]);

            if (!r->eager)
                Sleep(rnd(&r->rng) % 4);
        }

        if (raw != INVALID_HANDLE_VALUE)
            CloseHandle(raw);

        if (!n)
            Sleep(1);           /* the disk isn't there (yet, or any more) */
    }

    return 0;
}

static int readers(const wchar_t* dir, uint32_t files, uint32_t threads, uint32_t seconds) {
    static reader_t r[MAX_THREADS];
    HANDLE h[MAX_THREADS];

    threads = min(threads, MAX_THREADS);

    for (uint32_t i = 0; i < threads; i++) {
        r[i] = (reader_t){ dir, files, seconds, (i + 1) * 0x9E3779B97F4A7C15ULL, i % 2 == 1 };
        h[i] = CreateThread(NULL, 0, reader, &r[i], 0, NULL);

        if (!h[i])
            return 1;
    }

    WaitForMultipleObjects(threads, h, TRUE, INFINITE);

    return 0;
}

/* ---- pages ---- */

#define PAGE 4096u
#define PAGES 1200u                     /* the most a file has */
#define PAGE_FILES 3u

/* A database changes its first pages most, a few at a time; a virtual machine's disk is written all over. (WinBtrfs
 * stopped writing after some thousands of commits of the first kind, in a file of about 300 pages.) */
static const struct { uint32_t pages, at_once; bool front; } kinds[PAGE_FILES] = {
    { 300, 12, true }, { PAGES, 64, false }, { 300, 12, true }
};

/* the page's content follows from its version; 0: zeros */
static void fill_page(uint64_t* page, uint32_t file, uint32_t n, uint32_t version) {
    for (uint32_t i = 0; i < PAGE / 8; i++)
        page[i] = version ? ((uint64_t)version << 32 | n << 8 | file) * 0x9E3779B97F4A7C15ULL + i : 0;
}

static int pages(const wchar_t* dir, uint32_t seconds, uint64_t seed) {
    static uint32_t version[PAGE_FILES][PAGES];
    static _Alignas(PAGE) uint64_t buf[PAGE / 8];
    static uint64_t want[PAGE / 8];
    HANDLE h[PAGE_FILES];
    wchar_t path[MAX_PATH];
    uint32_t count[PAGE_FILES] = { 0 }, flushes = 0, written = 0;
    uint64_t x = seed * 2 + 1;
    ULONGLONG end = GetTickCount64() + seconds * 1000ULL;
    DWORD n;

#define RND(m) (x ^= x << 13, x ^= x >> 7, x ^= x << 17, (uint32_t)((x >> 20) % (m)))
#define AT(o, p) ((o) = (OVERLAPPED){ .Offset = (p) * PAGE })
    for (uint32_t f = 0; f < PAGE_FILES; f++) {
        swprintf(path, MAX_PATH, L"%ls\\pages%u.bin", dir, f);

        h[f] = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS, 0, NULL);

        if (h[f] == INVALID_HANDLE_VALUE) {
            printf("FAIL creating a file: error %lu\n", GetLastError());

            return 1;
        }
    }

    while (GetTickCount64() < end) {
        uint32_t f = flushes / 4000 % PAGE_FILES, most = kinds[f].pages, some = 1 + RND(kinds[f].at_once);
        OVERLAPPED o;

        if (count[f] > most / 2 && RND(2000) == 0) {    /* shorter, as after VACUUM */
            LARGE_INTEGER size;

            count[f] = RND(count[f]);

            memset(&version[f][count[f]], 0, (PAGES - count[f]) * sizeof(version[f][0]));

            size.QuadPart = (LONGLONG)count[f] * PAGE;

            if (!SetFilePointerEx(h[f], size, NULL, FILE_BEGIN) || !SetEndOfFile(h[f])) {
                printf("FAIL shortening file %u: error %lu\n", f, GetLastError());

                return 1;
            }
        }

        for (uint32_t i = 0; i < some; i++) {
            uint32_t range = min(count[f] + 8, most), p = count[f] < most / 2 ? count[f] : RND(range);

            if (kinds[f].front && count[f] >= most / 2)
                p = (uint32_t)((uint64_t)p * p / range * p / range);

            fill_page(buf, f, p, ++written);
            AT(o, p);

            if (!WriteFile(h[f], buf, PAGE, &n, &o) || n != PAGE) {
                printf("FAIL writing page %u of file %u after %u flushes: error %lu\n", p, f, flushes, GetLastError());

                return 1;
            }

            version[f][p] = written;
            count[f] = max(count[f], p + 1);
        }

        if (!FlushFileBuffers(h[f])) {
            printf("FAIL flushing file %u after %u flushes: error %lu\n", f, flushes, GetLastError());

            return 1;
        }

        flushes++;
    }

    for (uint32_t f = 0; f < PAGE_FILES; f++) {
        CloseHandle(h[f]);
        swprintf(path, MAX_PATH, L"%ls\\pages%u.bin", dir, f);

        h[f] = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);

        if (h[f] == INVALID_HANDLE_VALUE || GetFileSize(h[f], NULL) != count[f] * PAGE) {
            printf("FAIL file %u has not the %u pages it should\n", f, count[f]);

            return 1;
        }

        for (uint32_t p = 0; p < count[f]; p++) {
            fill_page(want, f, p, version[f][p]);

            if (!ReadFile(h[f], buf, PAGE, &n, NULL) || n != PAGE || memcmp(buf, want, PAGE)) {
                printf("FAIL page %u of file %u isn't what was written\n", p, f);

                return 1;
            }
        }

        CloseHandle(h[f]);
    }
#undef RND
#undef AT
    printf("PAGES_OK %u pages written, %u flushes\n", written, flushes);

    return 0;
}

/* ---- a slow disk ---- */

static volatile LONG big_done;
static const wchar_t* slow_dir;
enum { CREATE, REWRITE, RENAME, LIST, REMOVE, FLUSH, NSMALL };
static const char* const small_name[NSMALL] = { "create", "rewrite", "rename", "list", "delete", "flush" };
static struct { double worst, sum; uint32_t n; } took[NSMALL];

static double seconds_now(void) {
    LARGE_INTEGER c, f;

    QueryPerformanceCounter(&c);
    QueryPerformanceFrequency(&f);

    return (double)c.QuadPart / (double)f.QuadPart;
}

static void count_time(int what, double since) {
    double t = seconds_now() - since;

    took[what].worst = max(took[what].worst, t);
    took[what].sum += t;
    took[what].n++;
}

static bool put_small(const wchar_t* path, uint32_t version, DWORD how, bool flush) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, how, 0, NULL);
    uint32_t text[1000];
    DWORD n = 0;
    bool ok;

    for (uint32_t i = 0; i < 1000; i++)
        text[i] = version + i;

    ok = h != INVALID_HANDLE_VALUE && WriteFile(h, text, sizeof(text), &n, NULL) && (!flush || FlushFileBuffers(h));

    if (!ok)
        printf("FAIL writing %ls: error %lu\n", path, GetLastError());

    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);

    return ok;
}

static bool same_small(const wchar_t* path, uint32_t version) {
    HANDLE h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
    uint32_t text[1000];
    DWORD n = 0;
    bool ok = h != INVALID_HANDLE_VALUE && ReadFile(h, text, sizeof(text), &n, NULL) && n == sizeof(text);

    for (uint32_t i = 0; ok && i < 1000; i++)
        ok = text[i] == version + i;

    if (!ok)
        printf("FAIL %ls isn't what was written (error %lu)\n", path, GetLastError());

    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);

    return ok;
}

/* exit code: the files left, or -1 */
static DWORD WINAPI small_files(void* arg) {
    wchar_t a[MAX_PATH], b[MAX_PATH];
    uint32_t i;

    for (i = 0; !big_done; i++) {
        WIN32_FIND_DATAW d;
        HANDLE f;
        double t = seconds_now();

        swprintf(a, MAX_PATH, L"%ls\\new%u", slow_dir, i);
        swprintf(b, MAX_PATH, L"%ls\\small%u", slow_dir, i);

        if (!put_small(a, i, CREATE_NEW, false))
            return (DWORD)-1;

        count_time(CREATE, t), t = seconds_now();

        if (!put_small(a, i * 7, CREATE_ALWAYS, false))
            return (DWORD)-1;

        count_time(REWRITE, t), t = seconds_now();

        if (!MoveFileW(a, b)) {
            printf("FAIL renaming %ls: error %lu\n", a, GetLastError());

            return (DWORD)-1;
        }

        count_time(RENAME, t), t = seconds_now();

        swprintf(a, MAX_PATH, L"%ls\\*", slow_dir);

        f = FindFirstFileW(a, &d);

        while (f != INVALID_HANDLE_VALUE && FindNextFileW(f, &d))
            ;

        FindClose(f);

        count_time(LIST, t), t = seconds_now();

        if (i >= 100) {                 /* the newest 100 stay */
            swprintf(a, MAX_PATH, L"%ls\\small%u", slow_dir, i - 100);

            if (!same_small(a, (i - 100) * 7) || !DeleteFileW(a)) {
                printf("FAIL deleting %ls: error %lu\n", a, GetLastError());

                return (DWORD)-1;
            }

            count_time(REMOVE, t);
        }

        if (i % 20 == 19) {
            t = seconds_now();

            swprintf(a, MAX_PATH, L"%ls\\saved", slow_dir);

            if (!put_small(a, i, CREATE_ALWAYS, true))
                return (DWORD)-1;

            count_time(FLUSH, t);
        }

        Sleep(50);
    }

    return i;
}

static int slow(const wchar_t* dir, uint32_t mib) {
    uint64_t* buf = VirtualAlloc(NULL, 1 << 20, MEM_COMMIT, PAGE_READWRITE);
    wchar_t path[MAX_PATH];
    double start = seconds_now(), written, flushed;
    HANDLE h, other;
    DWORD n, count;

    slow_dir = dir;

    swprintf(path, MAX_PATH, L"%ls\\big", dir);

    h = CreateFileW(path, GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS, FILE_FLAG_SEQUENTIAL_SCAN, NULL);
    other = CreateThread(NULL, 0, small_files, NULL, 0, NULL);

    if (!buf || h == INVALID_HANDLE_VALUE || !other) {
        printf("FAIL starting: error %lu\n", GetLastError());

        return 1;
    }

    for (uint32_t m = 0; m < mib; m++) {
        for (uint32_t i = 0; i < 1 << 17; i++)
            buf[i] = ((uint64_t)m << 17 | i) * 0x9E3779B97F4A7C15ULL;

        if (!WriteFile(h, buf, 1 << 20, &n, NULL) || n != 1 << 20) {
            printf("FAIL writing the big file at %u MiB: error %lu\n", m, GetLastError());

            return 1;
        }
    }

    written = seconds_now() - start;

    if (!FlushFileBuffers(h)) {
        printf("FAIL flushing the big file: error %lu\n", GetLastError());

        return 1;
    }

    flushed = seconds_now() - start;

    CloseHandle(h);
    InterlockedExchange(&big_done, 1);

    if (WaitForSingleObject(other, 300000) || !GetExitCodeThread(other, &count) || count == (DWORD)-1) {
        printf("FAIL the small files\n");

        return 1;
    }

    for (uint32_t i = count > 100 ? count - 100 : 0; i < count; i++) {
        swprintf(path, MAX_PATH, L"%ls\\small%u", dir, i);

        if (!same_small(path, i * 7))
            return 1;
    }

    swprintf(path, MAX_PATH, L"%ls\\big", dir);

    h = CreateFileW(path, GENERIC_READ, 0, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);

    for (uint32_t m = 0; m < mib; m++) {
        bool ok = ReadFile(h, buf, 1 << 20, &n, NULL) && n == 1 << 20;

        for (uint32_t i = 0; ok && i < 1 << 17; i++)
            ok = buf[i] == ((uint64_t)m << 17 | i) * 0x9E3779B97F4A7C15ULL;

        if (!ok) {
            printf("FAIL the big file at %u MiB isn't what was written (error %lu)\n", m, GetLastError());

            return 1;
        }
    }

    CloseHandle(h);
    printf("the big file: written in %.1f s, on the disk after %.1f s\n", written, flushed);

    for (int i = 0; i < NSMALL; i++)
        printf("%s: %u, %.3f s each, %.3f s the longest\n", small_name[i], took[i].n, took[i].sum / max(took[i].n, 1),
               took[i].worst);

    printf("SLOW_OK\n");

    return 0;
}

int wmain(int argc, wchar_t** argv) {
    setvbuf(stdout, NULL, _IONBF, 0);

    if (argc == 6 && !wcscmp(argv[1], L"records"))
        return do_records(argv[2], wcstoul(argv[3], NULL, 10), wcstoul(argv[4], NULL, 10),
                          _wcstoui64(argv[5], NULL, 10));

    if (argc == 6 && !wcscmp(argv[1], L"sqlite"))
        return do_sqlite(argv[2], wcstoul(argv[3], NULL, 10), wcstoul(argv[4], NULL, 10), argv[5]);

    if (argc == 5 && !wcscmp(argv[1], L"sqlite-ack"))
        return sqlite_ack(argv[2], argv[3], argv[4]);

    if (argc == 4 && !wcscmp(argv[1], L"sqlite-check"))
        return sqlite_check(argv[2], wcstol(argv[3], NULL, 10));

    if (argc == 5 && !wcscmp(argv[1], L"sqlite-worker"))
        return sqlite_worker(argv[2], wcstoul(argv[3], NULL, 10), wcstoul(argv[4], NULL, 10));

    if (argc == 3 && !wcscmp(argv[1], L"mapped"))
        return mapped_files(argv[2]);

    if (argc == 5 && !wcscmp(argv[1], L"pages"))
        return pages(argv[2], wcstoul(argv[3], NULL, 10), _wcstoui64(argv[4], NULL, 10));

    if (argc == 4 && !wcscmp(argv[1], L"slow"))
        return slow(argv[2], wcstoul(argv[3], NULL, 10));

    if (argc == 6 && !wcscmp(argv[1], L"readers"))
        return readers(argv[2], wcstoul(argv[3], NULL, 10), wcstoul(argv[4], NULL, 10), wcstoul(argv[5], NULL, 10));

    printf("usage: see the comment at the top of shared.c\n");

    return 2;
}
