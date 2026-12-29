// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// SQLite databases, using Windows' own winsqlite3.dll.

#include "shared.h"

#define KEPT 300 // number of rows that each process keeps in the table

typedef struct sqlite3 sqlite3;
typedef int (*row_callback)(void*, int, char**, char**);
static int (*db_open)(const char*, sqlite3**);
static int (*db_exec)(sqlite3*, const char*, row_callback, void*, char**);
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

static sqlite3* open_database(const wchar_t* path) {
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

// Runs a statement. out is set to the first column of the first row.
static bool run_sql(sqlite3* db, const char* text, char* out) {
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

static bool is_sound(sqlite3* db, const char* check) {
    char got[200];

    if (!run_sql(db, check, got))
        return false;

    if (!strcmp(got, "ok"))
        return true;

    printf("FAIL %s says %s\n", check, got);

    return false;
}

static bool do_transaction(sqlite3* db, uint32_t process, int n) {
    char text[300];

    snprintf(text, sizeof(text),
             "BEGIN IMMEDIATE; INSERT INTO t VALUES(%u, %d, randomblob(%d)); DELETE FROM t WHERE p = %u AND n <= %d; "
             "UPDATE total SET n = n + 1; %s COMMIT",
             process, n, 50 + n * 37 % 6000, process, n - KEPT,
             n % 5 == 4 ? "DELETE FROM junk; INSERT INTO junk SELECT randomblob(3000) FROM t LIMIT 20;" : "");

    return run_sql(db, text, NULL);
}

// Creates a new database and its tables, using this journal mode.
static sqlite3* create_database(const wchar_t* path, const wchar_t* mode) {
    char text[300], got[200], want[20];
    sqlite3* db = open_database(path);

    if (!db)
        return NULL;

    snprintf(want, sizeof(want), "%ls", mode);
    snprintf(text, sizeof(text), "PRAGMA journal_mode=%s", want);

    if (!run_sql(db, text, got))
        return NULL;

    if (_stricmp(got, want)) {
        printf("FAIL journal_mode is %s\n", got);

        return NULL;
    }

    if (!run_sql(db,
                 "CREATE TABLE t(p, n, b); CREATE UNIQUE INDEX i ON t(p, n); CREATE TABLE junk(b); "
                 "CREATE TABLE total(n); INSERT INTO total VALUES(0)",
                 NULL))
        return NULL;

    return db;
}

// The exit code is the number of transactions committed, or -1 on failure.
int run_sqlite_worker(int argc, wchar_t** argv) {
    sqlite3* db = open_database(argv[0]);
    uint32_t process = wcstoul(argv[1], NULL, 10);
    ULONGLONG end = GetTickCount64() + wcstoul(argv[2], NULL, 10) * 1000ULL;
    int n = 0;

    if (!db)
        return -1;

    for (; GetTickCount64() < end; n++) {
        if (!do_transaction(db, process, n))
            return -1;

        if (n % 50 == 49 && !is_sound(db, "PRAGMA quick_check"))
            return -1;
    }

    db_close(db);

    return n;
}

int run_sqlite_ack(int argc, wchar_t** argv) {
    HANDLE h = CreateFileW(argv[2], GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS, 0, NULL);
    sqlite3* db = create_database(argv[0], argv[1]);

    if (h == INVALID_HANDLE_VALUE || !db)
        return 1;

    for (int n = 0;; n++) {
        char text[20];

        if (!do_transaction(db, 0, n))
            return 1;

        snprintf(text, sizeof(text), "%10d", n + 1);
        write_exactly(h, 0, text, 10, "writing the count");
    }
}

int run_sqlite_check(int argc, wchar_t** argv) {
    int least = wcstol(argv[1], NULL, 10), n;
    sqlite3* db = open_database(argv[0]);
    char got[200];

    if (!db || !is_sound(db, "PRAGMA integrity_check") || !run_sql(db, "SELECT n FROM total", got))
        return 1;

    n = atoi(got);

    if (n < least) {
        printf("FAIL %d transactions were committed, the database has %d\n", least, n);

        return 1;
    }

    if (!run_sql(db, "SELECT count(*) || ' ' || ifnull(max(n), -1) FROM t", got))
        return 1;

    if (atoi(got) != min(n, KEPT) || atoi(strchr(got, ' ')) != n - 1) {
        printf("FAIL %d transactions, but the rows are: %s\n", n, got);

        return 1;
    }

    db_close(db);
    printf("SQLITE_OK %d transactions, %d were told\n", n, least);

    return 0;
}

static HANDLE start_worker(const wchar_t* path, uint32_t process, uint32_t seconds) {
    STARTUPINFOW startup = {
        .cb = sizeof(startup),
        .dwFlags = STARTF_USESTDHANDLES,
        .hStdOutput = GetStdHandle(STD_OUTPUT_HANDLE),
        .hStdError = GetStdHandle(STD_ERROR_HANDLE),
    };

    wchar_t self[MAX_PATH], command[2000];
    PROCESS_INFORMATION info;

    GetModuleFileNameW(NULL, self, MAX_PATH);
    SetHandleInformation(startup.hStdOutput, HANDLE_FLAG_INHERIT, HANDLE_FLAG_INHERIT);
    swprintf(command, ARRAYSIZE(command), L"\"%ls\" sqlite-worker \"%ls\" %u %u", self, path, process, seconds);

    if (!CreateProcessW(NULL, command, NULL, NULL, TRUE, 0, NULL, NULL, &startup, &info))
        die("starting a process");

    CloseHandle(info.hThread);

    return info.hProcess;
}

static bool has_number(sqlite3* db, const char* query, long long want, const char* what) {
    char got[200];

    if (!run_sql(db, query, got))
        return false;

    if (_atoi64(got) == want)
        return true;

    printf("FAIL %lld %s, the database has %s\n", want, what, got);

    return false;
}

int run_sqlite(int argc, wchar_t** argv) {
    const wchar_t* path = argv[0];
    uint32_t processes = wcstoul(argv[1], NULL, 10);
    HANDLE handles[MAX_THREADS];
    long long total = 0, rows = 0;
    bool failed = false;
    sqlite3* db;

    if (!processes || processes > MAX_THREADS || !(db = create_database(path, argv[3])))
        return 1;

    db_close(db);

    for (uint32_t i = 0; i < processes; i++)
        handles[i] = start_worker(path, i, wcstoul(argv[2], NULL, 10));

    for (uint32_t i = 0; i < processes; i++) {
        DWORD code = (DWORD)-1;

        WaitForSingleObject(handles[i], INFINITE);
        GetExitCodeProcess(handles[i], &code);

        if ((int)code < 0) {
            printf("FAIL process %u: %08lx\n", i, code);

            failed = true;

            continue;
        }

        total += code;
        rows += min(code, KEPT);
    }

    if (failed || !(db = open_database(path)))
        return 1;

    if (!is_sound(db, "PRAGMA integrity_check") ||
        !has_number(db, "SELECT n FROM total", total, "transactions were committed") ||
        !has_number(db, "SELECT count(*) FROM t", rows, "rows were left"))
        return 1;

    db_close(db);
    printf("SQLITE_OK %lld transactions\n", total);

    return 0;
}
