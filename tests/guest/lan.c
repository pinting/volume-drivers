/* SPDX-License-Identifier: LGPL-2.1-or-later
 * Copyright (C) 2026 Dénes Tornyi */

/* A folder that is shared in the network, used through the share and locally at the same time
 * (runs in the Windows VM; the share is this computer's own).
 *
 *   lan coherent <local dir> <share's dir> <seed> <seconds>
 *       Random writes, appends, size changes, renames and deletions of a few files, each through
 *       one of the two paths, with handles that stay open and with new ones; what's read through
 *       either of them has to be the last thing written. The network client caches files for as
 *       long as the file system lets it (oplocks): with a read cache it's told of a change, but
 *       not waited for, so what the client reads may be old for a moment. Prints LAN_OK.
 *
 *   lan notify <local dir> <share's dir>
 *       A folder open in Explorer on another computer shows new files at once: change
 *       notifications arrive through the share. Prints NOTIFY_OK.
 *
 *   lan oplocks <file>
 *       What a background program does that wants to give way to others: an oplock on the file is
 *       granted, and broken by another program that opens, replaces or deletes the file, which
 *       waits until the holder has closed its handle, and then succeeds. A file that's open twice
 *       gets no oplock that lets one side cache writes. Prints OPLOCKS_OK, or
 *       OPLOCKS_NONE if the file system grants none.
 */

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winioctl.h>
#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <stdbool.h>
#include <string.h>

#define FILES 5
#define MAXSIZE (300u << 10)
#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

static uint64_t x;
static uint32_t rnd(uint32_t n) {
    x ^= x >> 12;
    x ^= x << 25;
    x ^= x >> 27;

    return (uint32_t)((x * 0x2545F4914F6CDD1DULL) >> 33) % n;
}

static const wchar_t* dirs[2];
static const char* const sides[2] = { "locally", "through the share" };

static struct file {
    bool exists;
    uint8_t* data;
    uint32_t size;
    HANDLE kept[2];
    char last[160];
} files[FILES];

static unsigned long steps, late;
static ULONGLONG latest;

static __declspec(noreturn) void die(const struct file* f, const char* what, int side) {
    DWORD err = GetLastError();

    printf("FAIL step %lu, file %d, %s %s: error %lu; last change: %s\n", steps, (int)(f - files), what, sides[side],
           err, f->last);

    exit(1);
}

static void path_of(const struct file* f, int side, wchar_t* out) {
    swprintf(out, MAX_PATH, L"%ls\\lan%d.dat", dirs[side], (int)(f - files));
}

static HANDLE open_file(const struct file* f, int side, DWORD disposition) {
    wchar_t path[MAX_PATH];
    HANDLE h;

    path_of(f, side, path);

    /* the client remembers for some seconds that a file wasn't there */
    for (int i = 0;; i++) {
        h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE | DELETE, SHARE_ALL, NULL, disposition, 0, NULL);

        if (h != INVALID_HANDLE_VALUE)
            return h;

        if (side == 0 || i == 150 || (GetLastError() != ERROR_FILE_NOT_FOUND && GetLastError() != ERROR_ACCESS_DENIED))
            die(f, "opening", side);

        Sleep(100);
    }
}

/* the handle for a step: one that stays open, or a new one */
static HANDLE take(struct file* f, int side, bool* fresh) {
    *fresh = rnd(3) == 0;

    if (*fresh)
        return open_file(f, side, OPEN_EXISTING);

    if (!f->kept[side])
        f->kept[side] = open_file(f, side, OPEN_EXISTING);

    return f->kept[side];
}

static void drop(struct file* f) {
    for (int s = 0; s < 2; s++) {
        if (f->kept[s])
            CloseHandle(f->kept[s]);

        f->kept[s] = NULL;
    }
}

static bool same(struct file* f, HANDLE h, int side, uint32_t off, uint32_t len, uint8_t* buf, char* why) {
    LARGE_INTEGER size;
    OVERLAPPED o = { 0 };
    DWORD n = 0, want = off >= f->size ? 0 : min(len, f->size - off);

    if (!GetFileSizeEx(h, &size))
        die(f, "asking for the size", side);

    if (size.QuadPart != f->size) {
        sprintf(why, "the size is %lld, not %u", size.QuadPart, f->size);

        return false;
    }

    o.Offset = off;

    if (!ReadFile(h, buf, len, &n, &o) && GetLastError() != ERROR_HANDLE_EOF)
        die(f, "reading", side);

    if (n != want) {
        sprintf(why, "%lu bytes at %u, not %lu", n, off, want);

        return false;
    }

    for (uint32_t i = 0; i < n; i++)
        if (buf[i] != f->data[off + i]) {
            sprintf(why, "byte %u is %02x, not %02x", off + i, buf[i], f->data[off + i]);

            return false;
        }

    return true;
}

static void verify(struct file* f, HANDLE h, int side, uint32_t off, uint32_t len, uint8_t* buf) {
    ULONGLONG t0 = GetTickCount64();
    char why[120];

    if (same(f, h, side, off, len, buf, why))
        return;

    /* only the client may be told late, and not much */
    while (side == 1 && GetTickCount64() - t0 < 3000) {
        Sleep(2);

        if (same(f, h, side, off, len, buf, why)) {
            late++;

            if (GetTickCount64() - t0 > latest)
                latest = GetTickCount64() - t0;

            return;
        }
    }

    printf("FAIL step %lu, file %d, read %s: %s (size %u); last change: %s\n", steps, (int)(f - files), sides[side],
           why, f->size, f->last);

    exit(1);
}

static int coherent(uint64_t seed, DWORD seconds) {
    uint8_t* buf = malloc(MAXSIZE);
    ULONGLONG end = GetTickCount64() + seconds * 1000ull;
    bool fresh;

    x = seed * 0x9E3779B97F4A7C15ULL + 1;

    for (int i = 0; i < FILES; i++) {
        wchar_t path[MAX_PATH];
        files[i].data = calloc(1, MAXSIZE);

        path_of(&files[i], 0, path);
        DeleteFileW(path); /* an earlier round's */
    }

    for (; GetTickCount64() < end; steps++) {
        struct file* f = &files[rnd(FILES)];
        int side = (int)rnd(2);
        uint32_t op = rnd(100), off, len;
        HANDLE h;
        DWORD n;

        if (!f->exists) {
            h = open_file(f, side, CREATE_NEW);
            f->exists = true;
            f->size = 0;

            sprintf(f->last, "created %s", sides[side]);
            CloseHandle(h);

            continue;
        }

        if (op < 40) { /* a write, often at the end */
            OVERLAPPED o = { 0 };
            off = rnd(3) ? rnd(f->size + 1) : f->size;
            len = 1 + rnd(rnd(4) ? 5000 : 70000);

            if (off + len > MAXSIZE)
                continue;

            h = take(f, side, &fresh);

            for (uint32_t i = 0; i < len; i++)
                buf[i] = (uint8_t)(steps * 31 + i * 7);

            o.Offset = off;

            if (!WriteFile(h, buf, len, &n, &o) || n != len)
                die(f, "writing", side);

            memcpy(f->data + off, buf, len);

            f->size = max(f->size, off + len);

            sprintf(f->last, "step %lu wrote %u+%u %s, %s handle", steps, off, len, sides[side],
                    fresh ? "a new" : "the open");

            if (rnd(8) == 0 && !FlushFileBuffers(h))
                die(f, "flushing", side);
        } else if (op < 48) { /* a new size */
            LARGE_INTEGER to;
            to.QuadPart = rnd(2) ? rnd(MAXSIZE) : rnd(f->size + 1);
            h = take(f, side, &fresh);

            if (!SetFilePointerEx(h, to, NULL, FILE_BEGIN) || !SetEndOfFile(h))
                die(f, "changing the size", side);

            if (to.QuadPart > f->size)
                memset(f->data + f->size, 0, (size_t)to.QuadPart - f->size);

            f->size = (uint32_t)to.QuadPart;

            sprintf(f->last, "step %lu set the size to %u %s, %s handle", steps, f->size, sides[side],
                    fresh ? "a new" : "the open");
        } else if (op < 50) { /* deleted */
            wchar_t path[MAX_PATH];

            drop(f);
            path_of(f, side, path);

            if (!DeleteFileW(path))
                die(f, "deleting", side);

            f->exists = false;

            continue;
        } else if (op < 53) { /* saved as a new file that takes the old one's place */
            wchar_t path[MAX_PATH], tmp[MAX_PATH];

            drop(f);
            path_of(f, side, path);
            swprintf(tmp, MAX_PATH, L"%ls\\new%lu.tmp", dirs[side], steps);

            h = CreateFileW(tmp, GENERIC_WRITE, 0, NULL, CREATE_NEW, 0, NULL);
            len = rnd(60000);

            memset(buf, (int)steps, len);

            if (h == INVALID_HANDLE_VALUE || !WriteFile(h, buf, len, &n, NULL))
                die(f, "writing the new file", side);

            CloseHandle(h);

            if (!MoveFileExW(tmp, path, MOVEFILE_REPLACE_EXISTING))
                die(f, "replacing", side);

            memcpy(f->data, buf, len);

            f->size = len;

            sprintf(f->last, "step %lu replaced it %s", steps, sides[side]);

            continue;
        } else {
            off = rnd(f->size + 1);
            len = 1 + rnd(rnd(4) ? 5000 : 70000);
            h = take(f, side, &fresh);

            verify(f, h, side, off, len, buf);
        }

        if (fresh)
            CloseHandle(h);
        else if (rnd(40) == 0)
            drop(f);
    }

    for (int i = 0; i < FILES; i++)
        for (int s = 0; files[i].exists && s < 2; s++) {
            HANDLE h = open_file(&files[i], s, OPEN_EXISTING);

            verify(&files[i], h, s, 0, MAXSIZE, buf);
            CloseHandle(h);
        }

    for (int i = 0; i < FILES; i++)
        drop(&files[i]);

    printf("LAN_OK %lu steps; %lu reads through the share were late, by up to %llu ms\n", steps, late, latest);

    return 0;
}

static int notify(void) {
    for (int i = 0; i < 20; i++) {
        /* watched through the share, changed locally, and the other way round */
        const wchar_t *watched = dirs[!(i & 1)], *changed = dirs[i & 1];
        wchar_t path[MAX_PATH];
        ULONGLONG t0;
        HANDLE w, h;

        w = FindFirstChangeNotificationW(watched, TRUE, FILE_NOTIFY_CHANGE_FILE_NAME);

        if (w == INVALID_HANDLE_VALUE) {
            printf("FAIL watching: error %lu\n", GetLastError());

            return 1;
        }

        Sleep(50);

        t0 = GetTickCount64();

        swprintf(path, MAX_PATH, L"%ls\\note%d.txt", changed, i);

        h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);

        CloseHandle(h);

        if (h == INVALID_HANDLE_VALUE || WaitForSingleObject(w, 5000) != WAIT_OBJECT_0) {
            printf("FAIL round %d: no notification within 5 s of a new file (%s)\n", i, sides[!(i & 1)]);

            return 1;
        }

        if (GetTickCount64() - t0 > latest)
            latest = GetTickCount64() - t0;

        FindCloseChangeNotification(w);
        DeleteFileW(path);
    }

    printf("NOTIFY_OK within %llu ms\n", latest);

    return 0;
}

/* the other programs: each has to wait for the holder, and then succeeds */
static DWORD WINAPI excluding(void* path) {
    HANDLE h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, 0, NULL, OPEN_EXISTING, 0, NULL);

    return h == INVALID_HANDLE_VALUE ? GetLastError() : CloseHandle(h) ? 0 : 1;
}

static DWORD WINAPI sharing(void* path) {
    HANDLE h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    return h == INVALID_HANDLE_VALUE ? GetLastError() : CloseHandle(h) ? 0 : 1;
}

static DWORD WINAPI replacing(void* path) {
    wchar_t tmp[MAX_PATH];
    HANDLE h;

    swprintf(tmp, MAX_PATH, L"%ls.new", (wchar_t*)path);

    h = CreateFileW(tmp, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return GetLastError();

    CloseHandle(h);

    return MoveFileExW(tmp, path, MOVEFILE_REPLACE_EXISTING) ? 0 : GetLastError();
}

static DWORD WINAPI deleting(void* path) {
    return DeleteFileW(path) ? 0 : GetLastError();
}

#ifndef FILE_FLAG_OPEN_REQUIRING_OPLOCK
#define FILE_FLAG_OPEN_REQUIRING_OPLOCK 0x00040000
#endif
#define RH (OPLOCK_LEVEL_CACHE_READ | OPLOCK_LEVEL_CACHE_HANDLE)
#define RWH (RH | OPLOCK_LEVEL_CACHE_WRITE)

/* breaks the oplock the holder h has asked for with o, and has h closed as the answer */
static int broken_by(const char* name, HANDLE h, OVERLAPPED* o, LPTHREAD_START_ROUTINE other, wchar_t* path,
                     DWORD wait) {
    HANDLE t = CreateThread(NULL, 0, other, path, 0, NULL);
    DWORD err = 0;

    if (WaitForSingleObject(o->hEvent, 5000) != WAIT_OBJECT_0) {
        printf("FAIL %s: not told of the other program\n", name);

        return 1;
    }

    if (WaitForSingleObject(t, wait) == WAIT_OBJECT_0) {
        GetExitCodeThread(t, &err);
        printf("FAIL %s: the other program didn't wait (its error %lu)\n", name, err);

        return 1;
    }

    CloseHandle(h);

    if (WaitForSingleObject(t, 5000) != WAIT_OBJECT_0 || !GetExitCodeThread(t, &err) || err) {
        printf("FAIL %s: the other program had the error %lu\n", name, err);

        return 1;
    }

    CloseHandle(t);

    return 0;
}

/* asks for an oplock for the only handle there may be: 0 if it's granted, else the error */
static DWORD ask(HANDLE h, DWORD level) {
    REQUEST_OPLOCK_INPUT_BUFFER in = { REQUEST_OPLOCK_CURRENT_VERSION, sizeof(in), level,
                                       REQUEST_OPLOCK_INPUT_FLAG_REQUEST };

    REQUEST_OPLOCK_OUTPUT_BUFFER out = { .StructureVersion = REQUEST_OPLOCK_CURRENT_VERSION,
                                         .StructureLength = sizeof(out) };

    OVERLAPPED o = { .hEvent = CreateEventW(NULL, TRUE, FALSE, NULL) };
    DWORD err = DeviceIoControl(h, FSCTL_REQUEST_OPLOCK, &in, sizeof(in), &out, sizeof(out), NULL, &o) ? ERROR_SUCCESS
        : GetLastError(), n;

    if (err == ERROR_IO_PENDING) {
        CancelIoEx(h, &o);
        GetOverlappedResult(h, &o, &n, TRUE);

        err = ERROR_SUCCESS;
    } else if (err == ERROR_SUCCESS)
        err = ERROR_INVALID_DATA; /* (broken at once) */

    CloseHandle(o.hEvent);

    return err;
}

/* Nobody may cache writes of a file that somebody else has open, whatever the name it was opened by. */
static int not_alone(wchar_t* path) {
    wchar_t link[MAX_PATH];
    HANDLE a, b, m;
    void* view;
    DWORD alone, by_name, by_link, mapped;

    swprintf(link, MAX_PATH, L"%ls.link", path);
    DeleteFileW(link);

    a = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, FILE_FLAG_OVERLAPPED, NULL);

    if (a == INVALID_HANDLE_VALUE || !CreateHardLinkW(link, path, NULL)) {
        printf("FAIL making a hard link: error %lu\n", GetLastError());

        return 1;
    }

    alone = ask(a, RWH);
    b = CreateFileW(path, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);
    by_name = ask(a, RWH);

    CloseHandle(b);

    b = CreateFileW(link, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);
    by_link = ask(a, RWH);

    CloseHandle(b);

    m = CreateFileMappingW(a, NULL, PAGE_READWRITE, 0, 4096, NULL);
    view = MapViewOfFile(m, FILE_MAP_WRITE, 0, 0, 0);
    mapped = ask(a, RH);

    UnmapViewOfFile(view);
    CloseHandle(m);
    CloseHandle(a);
    DeleteFileW(link);
    printf("an oplock for the only handle: %lu; opened twice: %lu; opened by another name: %lu; mapped: %lu\n", alone,
           by_name, by_link, mapped);

    return alone || !by_name || !by_link;
}

static int oplocks(wchar_t* path) {
    static const struct { DWORD level; LPTHREAD_START_ROUTINE other; const char* name; } kinds[] = {
        { RH, excluding, "RH, opened exclusively" }, { RWH, excluding, "RWH, opened exclusively" }, { RWH, sharing,
                                                                                                      "RWH, opened" },
        { RH, replacing, "RH, replaced" }, { RH, deleting, "RH, deleted" },
        { 0, excluding, "filter, opened exclusively" }, { 1, sharing, "batch, opened" },
    };

    enum { KINDS = 2 * sizeof(kinds) / sizeof(kinds[0]), ROUNDS = 60 };
    DWORD n;

    /* often: whether the other program finds the handle gone, once it's told so, is a matter of microseconds */
    for (int i = 0; i < KINDS * ROUNDS; i++) {
        int k = i % KINDS;
        REQUEST_OPLOCK_INPUT_BUFFER in = { REQUEST_OPLOCK_CURRENT_VERSION, sizeof(in), kinds[k / 2].level,
                                           REQUEST_OPLOCK_INPUT_FLAG_REQUEST };

        REQUEST_OPLOCK_OUTPUT_BUFFER out = { .StructureVersion = REQUEST_OPLOCK_CURRENT_VERSION,
                                             .StructureLength = sizeof(out) };

        const char* name = kinds[k / 2].name;
        bool old = kinds[k / 2].level <= 1;
        OVERLAPPED o = { 0 };
        DWORD err;
        HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);

        if (h == INVALID_HANDLE_VALUE || !WriteFile(h, "some text", 9, &n, NULL)) {
            printf("FAIL making the file: error %lu\n", GetLastError());

            return 1;
        }

        CloseHandle(h);

        o.hEvent = CreateEventW(NULL, TRUE, FALSE, NULL);
        /* every other time the oplock comes with the open */
        h = CreateFileW(path, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING,
                        FILE_FLAG_OVERLAPPED | (k & 1 ? FILE_FLAG_OPEN_REQUIRING_OPLOCK : 0), NULL);

        if (h == INVALID_HANDLE_VALUE) {
            printf("FAIL opening: error %lu\n", GetLastError());

            return 1;
        }

        if (old
            ? DeviceIoControl(h, kinds[k / 2].level ? FSCTL_REQUEST_BATCH_OPLOCK : FSCTL_REQUEST_FILTER_OPLOCK, NULL, 0,
                              NULL, 0, NULL, &o)
            : DeviceIoControl(h, FSCTL_REQUEST_OPLOCK, &in, sizeof(in), &out, sizeof(out), NULL, &o)) {
            printf("FAIL %s: the oplock was broken at once\n", name);

            return 1;
        }

        err = GetLastError();

        if (err != ERROR_IO_PENDING) {
            printf(err == ERROR_INVALID_FUNCTION ||
                   err == ERROR_NOT_SUPPORTED ? "OPLOCKS_NONE %s: error %lu\n" : "FAIL %s: error %lu\n", name, err);

            return 1;
        }

        if (broken_by(name, h, &o, kinds[k / 2].other, path, i < KINDS ? 200 : 5))
            return 1;

        CloseHandle(o.hEvent);
    }

    if (not_alone(path))
        return 1;

    printf("OPLOCKS_OK\n");

    return 0;
}

int wmain(int argc, wchar_t** argv) {
    setvbuf(stdout, NULL, _IONBF, 0);

    if (argc >= 4) {
        dirs[0] = argv[2];
        dirs[1] = argv[3];
    }

    if (argc == 6 && !wcscmp(argv[1], L"coherent"))
        return coherent(_wcstoui64(argv[4], NULL, 10), wcstoul(argv[5], NULL, 10));

    if (argc == 4 && !wcscmp(argv[1], L"notify"))
        return notify();

    if (argc == 3 && !wcscmp(argv[1], L"oplocks"))
        return oplocks(argv[2]);

    printf("usage: see the comment at the top of lan.c\n");

    return 64;
}
