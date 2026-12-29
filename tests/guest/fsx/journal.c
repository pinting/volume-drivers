// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Does durable operations and logs them, for tests that cut the power.

#include "fsx.h"

// The schedule has to match journalSchedule() in tests/internal/common/pattern.
#define NEW_FILE_STREAM(k) (1000000ULL + (k))
#define SIZE_STREAM(k) (2000000ULL + (k))
#define OVERWRITE_STREAM(k) (3000000ULL + (k))
#define CONFIG_STREAM(k) (4000000ULL + (k))

typedef struct {
    const wchar_t* dir;
    uint64_t seed;
    bool through; // use write-through handles rather than FlushFileBuffers
    HANDLE log;
    uint8_t* buf;
} journal;

// Some files are small, as most files are, and can be stored in the metadata.
static uint64_t choose_size(const journal* j, uint64_t k) {
    uint64_t max = k % 7 == 0 ? 3u << 20 : k % 7 % 3 == 2 ? 5000 : 200u << 10;

    return 1 + make_number(j->seed, SIZE_STREAM(k)) % max;
}

static size_t choose_config_size(uint64_t k) {
    return k % 10 == 4 ? 100000 + (size_t)k : 300 + (size_t)k % 40 * 100;
}

static void acknowledge(const journal* j, const char* op, uint64_t k) {
    char line[64];
    DWORD done;
    int n = snprintf(line, sizeof(line), "%s %llu\r\n", op, (unsigned long long)k);

    if (!WriteFile(j->log, line, (DWORD)n, &done, NULL) || !FlushFileBuffers(j->log))
        die("ack");
}

// Opens file k. Returns INVALID_HANDLE_VALUE on failure.
static HANDLE open_numbered(const journal* j, uint64_t k, DWORD access, DWORD disposition, wchar_t* path) {
    swprintf(path, MAX_PATH, L"%ls\\f%06llu.bin", j->dir, (unsigned long long)k);

    return CreateFileW(path, access, 0, NULL, disposition, j->through ? FILE_FLAG_WRITE_THROUGH : 0, NULL);
}

static void flush_and_close(const journal* j, HANDLE h, const char* what) {
    if (!j->through && !FlushFileBuffers(h))
        die(what);

    CloseHandle(h);
}

static void flush_folder(const journal* j) {
    HANDLE h;

    if (j->through)
        return;

    h = CreateFileW(j->dir, GENERIC_WRITE, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("open for flush");

    flush_and_close(j, h, "FlushFileBuffers");
}

static void create_file(const journal* j, uint64_t k) {
    size_t size = (size_t)choose_size(j, k);
    wchar_t path[MAX_PATH];
    HANDLE h = open_numbered(j, k, GENERIC_WRITE, CREATE_ALWAYS, path);

    if (h == INVALID_HANDLE_VALUE)
        die("create");

    make_bytes(j->seed, NEW_FILE_STREAM(k), j->buf, size);
    write_all(h, j->buf, size / 3, "write part 1");
    write_all(h, j->buf + size / 3, size - size / 3, "write part 2");
    flush_and_close(j, h, "flush new file");
}

static void overwrite_file(const journal* j, uint64_t k) {
    uint64_t older = k - 3, size = choose_size(j, older), current;
    uint64_t offset = make_number(j->seed, OVERWRITE_STREAM(k)) % size;
    uint64_t length = 1 + make_number(j->seed, OVERWRITE_STREAM(k) + 500000) % 70000;
    wchar_t path[MAX_PATH];
    HANDLE h = open_numbered(j, older, GENERIC_WRITE, OPEN_EXISTING, path);

    // the file has been deleted or truncated since, in which case the schedule does nothing
    if (h == INVALID_HANDLE_VALUE)
        return;

    current = min(size, get_size(h));

    if (offset < current) {
        length = min(length, current - offset);

        make_bytes(j->seed, OVERWRITE_STREAM(k) + 900000, j->buf, (size_t)length);
        write_at(h, offset, j->buf, (size_t)length, "overwrite");
    }

    flush_and_close(j, h, "flush overwrite");
}

static void replace_config(const journal* j, uint64_t k) {
    size_t size = choose_config_size(k);
    wchar_t new_path[MAX_PATH], path[MAX_PATH];
    HANDLE h;

    swprintf(new_path, MAX_PATH, L"%ls\\config.tmp", j->dir);
    swprintf(path, MAX_PATH, L"%ls\\config.dat", j->dir);

    h = CreateFileW(new_path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, j->through ? FILE_FLAG_WRITE_THROUGH : 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("create config.tmp");

    make_bytes(j->seed, CONFIG_STREAM(k), j->buf, size);
    write_all(h, j->buf, size, "write config.tmp");
    flush_and_close(j, h, "flush config.tmp");

    if (!MoveFileExW(new_path, path, MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH))
        die("replace config.dat");

    flush_folder(j);
}

static void halve_file(const journal* j, uint64_t k) {
    wchar_t path[MAX_PATH];
    HANDLE h = open_numbered(j, k - 6, GENERIC_WRITE, OPEN_EXISTING, path);

    if (h == INVALID_HANDLE_VALUE)
        return;

    set_size(h, get_size(h) / 2, "truncate");
    flush_and_close(j, h, "flush truncate");
}

static void delete_file(const journal* j, uint64_t k) {
    FILE_DISPOSITION_INFO disposition = { .DeleteFile = TRUE };
    wchar_t path[MAX_PATH];
    HANDLE h = open_numbered(j, k - 10, DELETE, OPEN_EXISTING, path);

    if (h == INVALID_HANDLE_VALUE)
        die("open for delete");

    // the handle that DeleteFile uses isn't write-through
    if (j->through && !SetFileInformationByHandle(h, FileDispositionInfo, &disposition, sizeof(disposition)))
        die("delete");

    CloseHandle(h);

    if (!j->through && !DeleteFileW(path))
        die("delete");

    flush_folder(j);
}

static void do_step(const journal* j, uint64_t k) {
    create_file(j, k);
    acknowledge(j, "F", k);

    if (k % 3 == 2 && k >= 3) {
        overwrite_file(j, k);
        acknowledge(j, "O", k);
    }

    if (k % 5 == 4) {
        replace_config(j, k);
        acknowledge(j, "R", k);
    }

    if (k % 13 == 12) {
        halve_file(j, k);
        acknowledge(j, "T", k);
    }

    if (k % 11 == 10) {
        delete_file(j, k);
        acknowledge(j, "D", k);
    }
}

static int run(journal j, const wchar_t* log, DWORD seconds) {
    ULONGLONG end = GetTickCount64() + (ULONGLONG)seconds * 1000;
    uint64_t k = 0;

    j.buf = malloc(4u << 20);
    j.log = CreateFileW(log, GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS, FILE_FLAG_WRITE_THROUGH, NULL);

    if (!j.buf || j.log == INVALID_HANDLE_VALUE)
        die("create acklog");

    CreateDirectoryW(j.dir, NULL);
    flush_folder(&j);
    acknowledge(&j, "START", j.seed);

    for (; GetTickCount64() < end; k++)
        do_step(&j, k);

    acknowledge(&j, "END", k);
    CloseHandle(j.log);
    printf("JOURNAL_DONE k=%llu\n", (unsigned long long)k);

    return 0;
}

int run_journal(int argc, wchar_t** argv) {
    journal j = { .dir = argv[0], .seed = _wcstoui64(argv[2], NULL, 10) };

    return run(j, argv[1], wcstoul(argv[3], NULL, 10));
}

int run_through(int argc, wchar_t** argv) {
    journal j = { .dir = argv[0], .seed = _wcstoui64(argv[2], NULL, 10), .through = true };

    return run(j, argv[1], wcstoul(argv[3], NULL, 10));
}
