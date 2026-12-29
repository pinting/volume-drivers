// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// The stress test (test B10).
//
// Each writer has its own files, and a model of their contents in memory. It does writes (cached,
// with occasional unbuffered ones on the same files), truncates and extends files, replaces them by
// renaming, deletes them, clones ranges from its other files, and flushes them. It also reads files
// and compares them with the model. Every now and then, we pause the writers and take a snapshot of
// the subvolume along with the hashes of the model. The snapshots are checked later, and half of
// them get deleted while the writers carry on. There's a balance halfway through.

#include "btrtest.h"

#define WRITERS 4
#define FILES 10
#define FILE_MAX (4u << 20)
#define SNAPSHOTS 256
#define READ_SIZE (1u << 20)
#define FROZEN 10000 // maximum time in ms for a single operation, as nobody would wait longer than that
#define HASH_START 0xcbf29ce484222325ULL

typedef struct {
    uint8_t* data; // FILE_MAX bytes, zeroed from size onwards
    uint32_t size;
    bool exists;
} file;

typedef struct {
    int id;
    uint64_t random;
    file files[FILES];
    unsigned long operations, reads;
    uint8_t* buf; // FILE_MAX bytes, page-aligned for unbuffered writes
    uint8_t* read_buf;
    volatile wchar_t doing; // letter of the current operation, or 0
    volatile ULONGLONG since;
} writer;

typedef enum { SNAPSHOT_NONE, SNAPSHOT_TAKEN, SNAPSHOT_CHECKED, SNAPSHOT_DELETED } snapshot_state;

typedef struct {
    bool exists[WRITERS][FILES];
    uint32_t size[WRITERS][FILES];
    uint64_t hash[WRITERS][FILES];
    snapshot_state state;
} snapshot;

// What a file should contain. For files in a snapshot we only have the hash.
typedef struct {
    bool exists;
    uint32_t size;
    const uint8_t* data;
    uint64_t hash;
} expectation;

static SRWLOCK lock = SRWLOCK_INIT; // writers take this shared for each operation
static volatile LONG stopped, failed;
static const wchar_t *subvolume, *snapshot_dir;
static const wchar_t* chosen = L"wutrdcvfsb";
static writer writers[WRITERS];
static snapshot snapshots[SNAPSHOTS];
static int taken;
static unsigned long checked, deleted;
static ULONGLONG started;
static uint8_t* check_buf; // READ_SIZE bytes, for checking snapshots
static ULONGLONG longest; // duration of the slowest operation in ms
static wchar_t longest_operation;

static bool is_chosen(wchar_t operation) {
    return wcschr(chosen, operation) != NULL;
}

static void fail(const char* format, ...) {
    DWORD error = GetLastError();
    va_list args;

    va_start(args, format);
    fprintf(stderr, "STRESS FAIL: ");
    vfprintf(stderr, format, args);
    fprintf(stderr, " (last error %lu)\n", error);
    va_end(args);
    InterlockedExchange(&failed, 1);
    InterlockedExchange(&stopped, 1);
}

static uint64_t hash_bytes(uint64_t hash, const uint8_t* p, size_t n) {
    for (size_t i = 0; i < n; i++)
        hash = (hash ^ p[i]) * 0x100000001b3ULL;

    return hash;
}

static void make_path(wchar_t* out, const wchar_t* dir, int w, int i, const wchar_t* extension) {
    swprintf(out, MAX_PATH, L"%ls\\w%d_%d.%ls", dir, w, i, extension);
}

static HANDLE open_shared(const wchar_t* path, DWORD access, DWORD disposition, DWORD flags) {
    return CreateFileW(path, access, SHARE_ALL, NULL, disposition, flags, NULL);
}

static bool set_size(HANDLE h, uint32_t size) {
    FILE_END_OF_FILE_INFO eof = { .EndOfFile.QuadPart = size };

    return SetFileInformationByHandle(h, FileEndOfFileInfo, &eof, sizeof(eof));
}

static uint32_t round_up(uint32_t n) {
    return (n + SECTOR - 1) & ~(uint32_t)(SECTOR - 1);
}

static void resize_model(file* f, uint32_t size) {
    if (size < f->size)
        memset(f->data + size, 0, f->size - size);

    f->size = size;
}

static void compare_contents(HANDLE h, const wchar_t* path, const expectation* want, uint8_t* buf) {
    uint64_t hash = HASH_START;
    LARGE_INTEGER size;
    DWORD got;

    if (!GetFileSizeEx(h, &size) || size.QuadPart != want->size) {
        fail("%ls: %lld bytes, not %lu", path, (long long)size.QuadPart, (unsigned long)want->size);

        return;
    }

    for (uint32_t at = 0, n; at < want->size; at += n) {
        n = min(want->size - at, READ_SIZE);

        if (!read_at(h, at, buf, n, &got) || got != n) {
            fail("%ls: read %lu bytes at %lu, got %lu", path, (unsigned long)n, (unsigned long)at, got);

            return;
        }

        if (want->data && memcmp(buf, want->data + at, n)) {
            uint32_t first = 0;

            while (buf[first] == want->data[at + first])
                first++;

            fail("%ls: differs at byte %lu of %lu", path, (unsigned long)(at + first), (unsigned long)want->size);

            return;
        }

        hash = hash_bytes(hash, buf, n);
    }

    if (!want->data && hash != want->hash)
        fail("%ls: differs from what the file held when the snapshot was taken", path);
}

static void check_file(const wchar_t* dir, int w, int i, const expectation* want, uint8_t* buf) {
    wchar_t path[MAX_PATH];
    HANDLE h;

    make_path(path, dir, w, i, L"bin");

    h = open_shared(path, GENERIC_READ, OPEN_EXISTING, 0);

    if (h == INVALID_HANDLE_VALUE) {
        if (want->exists || GetLastError() != ERROR_FILE_NOT_FOUND)
            fail("%ls: can't open (it should %s)", path, want->exists ? "be there" : "not be there");

        return;
    }

    if (want->exists)
        compare_contents(h, path, want, buf);
    else
        fail("%ls: there, but it was deleted", path);

    CloseHandle(h);
}

static void check_own_file(writer* w, int i) {
    const file* f = &w->files[i];
    expectation want = { .exists = f->exists, .size = f->size, .data = f->data };

    check_file(subvolume, w->id, i, &want, w->read_buf);
}

// Some of the files stay small, as Btrfs stores up to 2 KiB in the metadata.
static uint32_t get_max(int i) {
    return i % 3 ? FILE_MAX : 3 * SECTOR;
}

// One in five writes is unbuffered. As these have to be aligned, a write past the end of the file
// makes it end where the write does.
static void write_file(writer* w, int i, const wchar_t* path) {
    file* f = &w->files[i];
    bool unbuffered = is_chosen('u') && draw_below(&w->random, 5) == 0;
    uint32_t max = get_max(i);
    uint32_t past = max == FILE_MAX ? 64 << 10 : SECTOR; // how far beyond the end it can start
    uint32_t n = 1 + draw_below(&w->random, max == FILE_MAX ? 256 << 10 : 2 * SECTOR);
    uint32_t offset = draw_below(&w->random, min(f->size, max - past) + past);
    HANDLE h;

    if (unbuffered) {
        offset &= ~(uint32_t)(SECTOR - 1);
        n = round_up(n);
    }

    n = min(n, max - offset);
    h = open_shared(path, GENERIC_READ | GENERIC_WRITE, OPEN_ALWAYS, unbuffered ? FILE_FLAG_NO_BUFFERING : 0);

    if (h == INVALID_HANDLE_VALUE) {
        fail("%ls: open for a write", path);

        return;
    }

    draw_bytes(&w->random, w->buf, n);

    if (write_at(h, offset, w->buf, n)) {
        memcpy(f->data + offset, w->buf, n);

        f->size = max(f->size, offset + n);
        f->exists = true;
    } else
        fail("%ls: write of %lu at %lu%s", path, (unsigned long)n, (unsigned long)offset, unbuffered ? " (unbuffered)"
             : "");

    CloseHandle(h);
}

static void resize_file(writer* w, int i, const wchar_t* path) {
    file* f = &w->files[i];
    uint32_t size = draw_below(&w->random, get_max(i) + 1);
    HANDLE h = open_shared(path, GENERIC_WRITE, OPEN_ALWAYS, 0);

    if (h == INVALID_HANDLE_VALUE || !set_size(h, size)) {
        fail("%ls: set the size to %lu", path, (unsigned long)size);
    } else {
        resize_model(f, size);

        f->exists = true;
    }

    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);
}

// Replaces the file by renaming a new one to its name.
static void replace_file(writer* w, int i, const wchar_t* path) {
    file* f = &w->files[i];
    uint32_t size = draw_below(&w->random, min(get_max(i), 1u << 20));
    wchar_t new_path[MAX_PATH];
    bool written;
    HANDLE h;

    make_path(new_path, subvolume, w->id, i, L"tmp");
    draw_bytes(&w->random, w->buf, size);

    h = open_shared(new_path, GENERIC_WRITE, CREATE_ALWAYS, 0);
    written = h != INVALID_HANDLE_VALUE && write_at(h, 0, w->buf, size);

    if (!written)
        fail("%ls: write", new_path);

    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);

    if (!written)
        return;

    if (!MoveFileExW(new_path, path, MOVEFILE_REPLACE_EXISTING)) {
        fail("%ls: rename over %ls", new_path, path);

        return;
    }

    resize_model(f, 0);
    memcpy(f->data, w->buf, size);

    f->size = size;
    f->exists = true;
}

static void delete_file(writer* w, int i, const wchar_t* path) {
    file* f = &w->files[i];

    if (!DeleteFileW(path)) {
        if (f->exists || GetLastError() != ERROR_FILE_NOT_FOUND)
            fail("%ls: delete", path);

        return;
    }

    resize_model(f, 0);

    f->exists = false;
}

// Clones a range of another of the writer's files into this one.
static void clone_file(writer* w, int i, const wchar_t* path) {
    int other = (int)draw_below(&w->random, FILES);
    file *f = &w->files[i], *from = &w->files[other];
    uint32_t from_size = round_up(from->size); // the rest of its last sector is zeroes
    uint32_t max = get_max(i), offset, from_offset, n, size;
    wchar_t from_path[MAX_PATH];
    HANDLE h, from_handle;

    if (other == i || !from->exists || from_size == 0)
        return;

    from_offset = draw_below(&w->random, from_size / SECTOR) * SECTOR;
    n = (1 + draw_below(&w->random, (from_size - from_offset) / SECTOR)) * SECTOR;
    n = min(n, max); // this is a macro, so a random number in its arguments would be generated twice
    offset = draw_below(&w->random, (max - n) / SECTOR + 1) * SECTOR;
    // Size that the target needs. This is either up to the end of the range, or up to the end of
    // the data, as CopyFile does.
    size = offset + n;

    if (from_offset + n > from->size && draw_below(&w->random, 2))
        size -= from_offset + n - from->size;

    make_path(from_path, subvolume, w->id, other, L"bin");

    h = open_shared(path, GENERIC_READ | GENERIC_WRITE, OPEN_ALWAYS, 0);
    from_handle = open_shared(from_path, GENERIC_READ, OPEN_EXISTING, 0);

    if (h == INVALID_HANDLE_VALUE || from_handle == INVALID_HANDLE_VALUE) {
        fail("%ls, %ls: open for a clone", path, from_path);
    } else if (size > f->size && !set_size(h, size)) {
        fail("%ls: extend for a clone", path);
    } else {
        NTSTATUS status = clone_range(from_handle, from_offset, h, offset, n);

        f->size = max(f->size, size);
        f->exists = true;

        if (status >= 0)
            memcpy(f->data + offset, from->data + from_offset, min(f->size - offset, n));
        else
            fail("%ls: clone %lu bytes at %lu of %ls to %lu: %08lx", path, (unsigned long)n, (unsigned long)from_offset,
                 from_path, (unsigned long)offset, (unsigned long)status);
    }

    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);

    if (from_handle != INVALID_HANDLE_VALUE)
        CloseHandle(from_handle);
}

static void read_back(writer* w, int i, const wchar_t* path) {
    check_own_file(w, i);

    w->reads++;
}

static void flush_file(writer* w, int i, const wchar_t* path) {
    HANDLE h = open_shared(path, GENERIC_WRITE, OPEN_EXISTING, 0);

    if (h == INVALID_HANDLE_VALUE) {
        if (w->files[i].exists)
            fail("%ls: open for a flush", path);

        return;
    }

    if (!FlushFileBuffers(h))
        fail("%ls: flush", path);

    CloseHandle(h);
}

static void do_operation(writer* w) {
    static const struct {
        uint32_t below; // how often it's chosen, as a percentage (cumulative)
        wchar_t letter;
        void (*run)(writer* w, int i, const wchar_t* path);
    } operations[] = {
        { 35, 'w', write_file }, { 45, 't', resize_file }, { 55, 'r', replace_file }, { 60, 'd', delete_file },
        { 75, 'c', clone_file }, { 95, 'v', read_back }, { 100, 'f', flush_file },
    };

    uint32_t what = draw_below(&w->random, 100), k = 0;
    int i = (int)draw_below(&w->random, FILES);
    wchar_t path[MAX_PATH];

    while (what >= operations[k].below)
        k++;

    if (!is_chosen(operations[k].letter))
        return;

    make_path(path, subvolume, w->id, i, L"bin");

    w->since = GetTickCount64();
    w->doing = operations[k].letter;
    operations[k].run(w, i, path);
    w->doing = 0;
}

// Reports slow operations while they're still in progress, as a driver that's waiting for something
// looks like it's frozen.
static DWORD WINAPI watch_writers(void* p) {
    ULONGLONG told[WRITERS] = { 0 };

    for (;;) {
        Sleep(250);

        for (int i = 0; i < WRITERS; i++) {
            ULONGLONG since = writers[i].since, now = GetTickCount64();
            wchar_t doing = writers[i].doing;

            if (!doing || writers[i].since != since)
                continue;

            if (now - since > longest) {
                longest = now - since;
                longest_operation = doing;
            }

            if (now - since > 3000 && told[i] != since) {
                told[i] = since;
                printf("SLOW writer %d has been doing '%lc' for 3 s, %llu ms after the start\n", i, doing, now - started);
            }
        }
    }

    return 0;
}

static DWORD WINAPI run_writer(void* p) {
    writer* w = p;

    while (!stopped) {
        AcquireSRWLockShared(&lock);
        do_operation(w);
        ReleaseSRWLockShared(&lock);

        w->operations++;
    }

    return 0;
}

static void make_snapshot_path(wchar_t* out, int k) {
    swprintf(out, MAX_PATH, L"%ls\\s%d", snapshot_dir, k);
}

static void remember_files(snapshot* s) {
    for (int w = 0; w < WRITERS; w++)
        for (int i = 0; i < FILES; i++) {
            const file* f = &writers[w].files[i];

            s->exists[w][i] = f->exists;
            s->size[w][i] = f->size;
            s->hash[w][i] = hash_bytes(HASH_START, f->data, f->size);
        }
}

static void take_snapshot(void) {
    snapshot* s = &snapshots[taken];
    HANDLE dir = open_shared(snapshot_dir, FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING,
                             FILE_FLAG_BACKUP_SEMANTICS);

    HANDLE source = open_shared(subvolume, FILE_TRAVERSE | SYNCHRONIZE, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    wchar_t name[16];
    NTSTATUS status;

    if (dir == INVALID_HANDLE_VALUE || source == INVALID_HANDLE_VALUE) {
        fail("open for a snapshot");

        return;
    }

    swprintf(name, 16, L"s%d", taken);

    // Make sure that none of the writers is in the middle of something, as the snapshot has to
    // match the model.
    AcquireSRWLockExclusive(&lock);
    remember_files(s);

    status = snapshot_by_handle(dir, source, name);

    ReleaseSRWLockExclusive(&lock);

    if (status < 0)
        fail("snapshot %d: %08lx", taken, (unsigned long)status);
    else
        s->state = SNAPSHOT_TAKEN;

    taken++;

    CloseHandle(dir);
    CloseHandle(source);
}

static void check_snapshot(int k) {
    snapshot* s = &snapshots[k];
    wchar_t dir[MAX_PATH];

    make_snapshot_path(dir, k);

    for (int w = 0; w < WRITERS; w++)
        for (int i = 0; i < FILES; i++) {
            expectation want = { .exists = s->exists[w][i], .size = s->size[w][i], .hash = s->hash[w][i] };

            check_file(dir, w, i, &want, check_buf);
        }

    s->state = SNAPSHOT_CHECKED;
    checked++;
}

static void delete_snapshot(int k) {
    wchar_t dir[MAX_PATH], path[MAX_PATH];

    make_snapshot_path(dir, k);

    for (int w = 0; w < WRITERS; w++)
        for (int i = 0; i < FILES; i++) {
            make_path(path, dir, w, i, L"bin");

            if (!DeleteFileW(path) && GetLastError() != ERROR_FILE_NOT_FOUND)
                fail("%ls: delete", path);
        }

    if (!RemoveDirectoryW(dir))
        fail("%ls: delete the snapshot", dir);

    snapshots[k].state = SNAPSHOT_DELETED;
    deleted++;
}

// Takes a snapshot, checks the previous one, and deletes every other one that has been checked.
static void go_on_with_snapshots(void) {
    take_snapshot();

    if (!stopped && taken >= 2 && snapshots[taken - 2].state == SNAPSHOT_TAKEN)
        check_snapshot(taken - 2);

    if (!stopped && !is_chosen('k') && taken >= 3 && taken % 2 && snapshots[taken - 3].state == SNAPSHOT_CHECKED)
        delete_snapshot(taken - 3);
}

// Snapshots keep all of the old data. If more than 70% is in use, the volume would become full
// before the end of the test. This happened on a fast computer (ERROR_DISK_FULL), and it isn't what
// we're testing here.
static bool is_filling_up(void) {
    wchar_t root[4] = { subvolume[0], L':', L'\\', 0 };
    ULARGE_INTEGER available, total;

    return GetDiskFreeSpaceExW(root, &available, &total, NULL) && available.QuadPart < total.QuadPart / 10 * 3;
}

static void delete_oldest_snapshot(void) {
    for (int k = 0; k < taken; k++) {
        if (snapshots[k].state == SNAPSHOT_CHECKED) {
            delete_snapshot(k);

            return;
        }
    }
}

static void prepare_writers(uint64_t seed) {
    check_buf = malloc(READ_SIZE);

    if (!check_buf)
        die("memory");

    for (int i = 0; i < WRITERS; i++) {
        writer* w = &writers[i];

        w->id = i;
        w->random = (0x9E3779B97F4A7C15ULL * (uint64_t)(i + 1)) ^ (seed + 1);
        w->buf = VirtualAlloc(NULL, FILE_MAX, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
        w->read_buf = malloc(READ_SIZE);

        if (!w->buf || !w->read_buf)
            die("memory");

        for (int k = 0; k < FILES; k++) {
            w->files[k].data = VirtualAlloc(NULL, FILE_MAX, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

            if (!w->files[k].data)
                die("memory");
        }
    }
}

// Checks every file, and every snapshot that hasn't been checked yet.
static void check_all(void) {
    for (int w = 0; w < WRITERS; w++)
        for (int i = 0; i < FILES; i++)
            check_own_file(&writers[w], i);

    for (int k = 0; k < taken; k++)
        if (snapshots[k].state == SNAPSHOT_TAKEN)
            check_snapshot(k);
}

int run_stress(int argc, wchar_t** argv) {
    uint64_t seed = _wcstoui64(argv[2], NULL, 10), pauses = seed + 1;
    ULONGLONG start = GetTickCount64(), duration = (ULONGLONG)_wtoi(argv[3]) * 1000;
    unsigned long operations = 0, reads = 0;
    bool balanced = false;
    HANDLE threads[WRITERS];

    subvolume = argv[0];
    snapshot_dir = argv[1];

    if (argc >= 5)
        chosen = argv[4];

    started = start;
    enable_manage_volume();
    prepare_writers(seed);
    CreateThread(NULL, 0, watch_writers, NULL, 0, NULL);

    for (int w = 0; w < WRITERS; w++)
        threads[w] = CreateThread(NULL, 0, run_writer, &writers[w], 0, NULL);

    while (!stopped && GetTickCount64() < start + duration && taken < SNAPSHOTS) {
        Sleep(1500 + draw_below(&pauses, 1500));

        if (is_filling_up()) {
            if (is_chosen('k'))
                continue;

            delete_oldest_snapshot();
        }

        if (is_chosen('s') && !stopped)
            go_on_with_snapshots();

        if (!stopped && !balanced && is_chosen('b') && GetTickCount64() >= start + duration / 2) {
            balanced = true;

            balance(subvolume, NULL); // the writers carry on during this
        }
    }

    InterlockedExchange(&stopped, 1);
    WaitForMultipleObjects(WRITERS, threads, TRUE, INFINITE);

    if (longest > FROZEN)
        fail("an operation ('%lc') took %llu ms", longest_operation, longest);

    if (!failed)
        check_all();

    if (failed)
        return 2;

    for (int w = 0; w < WRITERS; w++) {
        operations += writers[w].operations;
        reads += writers[w].reads;
    }

    printf("STRESS ops=%lu reads=%lu snapshots=%d checked=%lu deleted=%lu balanced=%d longest=%llu ms ('%lc')\n",
           operations, reads, taken, checked, deleted, balanced, longest, longest_operation ? longest_operation : L'-');
    printf("STRESS_OK\n");

    return 0;
}
