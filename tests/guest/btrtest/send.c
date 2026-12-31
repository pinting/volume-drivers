// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests sending subvolumes, in the same way as btrfs send (tests B17, B18 and B46).

#include "btrtest.h"

static const wchar_t* churn_dir;
static volatile LONG churn_stop;

// Creates, deletes and flushes small files, so that the trees keep changing during the send.
static DWORD WINAPI churn_thread(void* p) {
    (void)p;

    for (unsigned i = 0; !churn_stop; i++) {
        wchar_t path[300];
        char data[3000];
        DWORD n;
        HANDLE h;

        swprintf(path, 300, L"%ls\\churn%u", churn_dir, i % 50);
        memset(data, 'a' + i % 26, sizeof(data));

        h = CreateFileW(path, GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS, 0, NULL);

        if (h == INVALID_HANDLE_VALUE || !WriteFile(h, data, sizeof(data), &n, NULL) ||
            (i % 10 == 0 && !FlushFileBuffers(h)))
            die("writing beside the send");

        CloseHandle(h);
        swprintf(path, 300, L"%ls\\churn%u", churn_dir, (i * 7 + 25) % 50);
        DeleteFileW(path);
    }

    return 0;
}

static NTSTATUS start_send(HANDLE h, int others, wchar_t** paths) {
    size_t len = offsetof(btrfs_send_subvol, clones) + (others ? others : 1) * sizeof(HANDLE);
    btrfs_send_subvol* b = calloc(1, len);
    NTSTATUS status;

    // the first of the others is the parent
    for (int i = 0; i < others; i++) {
        HANDLE o = !wcscmp(paths[i], L"-") ? NULL : open_path(paths[i], FILE_READ_ATTRIBUTES, OPEN_EXISTING);

        if (!i)
            b->parent = o;
        else
            b->clones[b->num_clones++] = o;
    }

    status = ctl(h, FSCTL_BTRFS_SEND_SUBVOL, b, (ULONG)len, NULL, 0);

    if (b->parent)
        CloseHandle(b->parent);

    for (ULONG i = 0; i < b->num_clones; i++)
        CloseHandle(b->clones[i]);

    free(b);

    return status;
}

static NTSTATUS read_send(HANDLE h, void* buf, ULONG len, ULONG* got) {
    IO_STATUS_BLOCK iosb = { 0 };
    NTSTATUS status = NtFsControlFile(h, NULL, NULL, NULL, &iosb, FSCTL_BTRFS_READ_SEND_BUFFER, NULL, 0, buf, len);

    *got = (ULONG)iosb.Information;

    return status;
}

// Writes the data returned by the driver to a file, until the end or an error. Returns the status.
static NTSTATUS copy_stream(HANDLE h, HANDLE to, uint64_t* total, unsigned* reads) {
    const ULONG size = 256 << 10; // a quarter of the driver's buffer, so that it often has to wait
    uint8_t* buf = malloc(size);

    for (;;) {
        ULONG n;
        DWORD written;
        NTSTATUS status = read_send(h, buf, size, &n);

        if (status < 0) {
            free(buf);

            return status;
        }

        if (n > size || !WriteFile(to, buf, n, &written, NULL))
            die("writing the stream");

        *total += n;
        (*reads)++;
    }
}

int run_send(int argc, wchar_t** argv) {
    static const char magic[17] = "btrfs-stream\0\1\0\0"; // followed by the version, which is 1
    static const uint8_t end[10] = { 0, 0, 0, 0, 21, 0, 0x50, 0x6c, 0xc9, 0x9d };
    uint64_t total = 0;
    unsigned reads = 0;
    HANDLE subvolume, stream, churn;
    NTSTATUS status;
    DWORD written;

    enable_manage_volume();

    stream = open_path(argv[0], GENERIC_WRITE, CREATE_ALWAYS);
    subvolume = open_path(argv[2], FILE_READ_ATTRIBUTES, OPEN_EXISTING);

    if (!WriteFile(stream, magic, sizeof(magic), &written, NULL))
        die("writing the stream");

    churn_dir = argv[1];
    churn = CreateThread(NULL, 0, churn_thread, NULL, 0, NULL);

    check(start_send(subvolume, argc - 3, argv + 3), "FSCTL_BTRFS_SEND_SUBVOL");

    status = copy_stream(subvolume, stream, &total, &reads);
    churn_stop = 1;

    WaitForSingleObject(churn, INFINITE);

    if (status != STATUS_END_OF_FILE)
        check(status, "FSCTL_BTRFS_READ_SEND_BUFFER");

    if (!WriteFile(stream, end, sizeof(end), &written, NULL) || !CloseHandle(stream))
        die("writing the stream");

    printf("SEND bytes=%llu reads=%u\nSEND_OK\n", (unsigned long long)total, reads);

    return 0;
}

static volatile LONG burning;

static DWORD WINAPI burn(void* p) {
    while (burning)
        YieldProcessor();

    return 0;
}

// Sends the subvolume and reads all of the data, over and over again.
static DWORD WINAPI read_sends(void* p) {
    const ULONG size = 1 << 20;
    uint8_t* buf = malloc(size);

    for (int i = 0; i < 5; i++) {
        HANDLE h = open_path(p, FILE_READ_ATTRIBUTES, OPEN_EXISTING);
        NTSTATUS status;
        ULONG n;

        check(start_send(h, 0, NULL), "FSCTL_BTRFS_SEND_SUBVOL");

        do {
            status = read_send(h, buf, size, &n);
        } while (status >= 0);

        if (status != STATUS_END_OF_FILE)
            check(status, "FSCTL_BTRFS_READ_SEND_BUFFER");

        CloseHandle(h);
        printf("send %d ended\n", i);
    }

    free(buf);

    return 0;
}

// On a busy computer, the program reading the data can ask for more before the driver's thread has
// finished.
int run_sendbusy(int argc, wchar_t** argv) {
    HANDLE reader, burners[64];
    SYSTEM_INFO system;
    DWORD count, result;

    enable_manage_volume();
    GetSystemInfo(&system);

    count = min(system.dwNumberOfProcessors, ARRAYSIZE(burners));
    burning = 1;

    for (DWORD i = 0; i < count; i++) {
        burners[i] = CreateThread(NULL, 0, burn, NULL, 0, NULL);
        SetThreadPriority(burners[i], THREAD_PRIORITY_HIGHEST);
    }

    reader = CreateThread(NULL, 0, read_sends, argv[0], CREATE_SUSPENDED, NULL);
    SetThreadPriority(reader, THREAD_PRIORITY_TIME_CRITICAL);
    ResumeThread(reader);

    result = WaitForSingleObject(reader, 120000);

    burning = 0;
    WaitForMultipleObjects(count, burners, TRUE, INFINITE);

    // give it more time, in case it's only slow
    if (result == WAIT_TIMEOUT && WaitForSingleObject(reader, 10000) == WAIT_TIMEOUT) {
        printf("FAIL reading the send hangs\n");

        return 1;
    }

    printf("SENDBUSY_OK\n");

    return 0;
}

static volatile LONG sends_ended, files_deleted, commits_done;

// Sends the subvolume and throws the data away at once, so that it nearly always waits for more.
static DWORD WINAPI send_forever(void* p) {
    const ULONG size = 1 << 20;
    uint8_t* buf = malloc(size);

    while (!churn_stop) {
        HANDLE h = open_path(p, FILE_READ_ATTRIBUTES, OPEN_EXISTING);
        NTSTATUS status;
        ULONG n;

        check(start_send(h, 0, NULL), "FSCTL_BTRFS_SEND_SUBVOL");

        do {
            status = read_send(h, buf, size, &n);
        } while (status >= 0);

        if (status != STATUS_END_OF_FILE)
            check(status, "FSCTL_BTRFS_READ_SEND_BUFFER");

        CloseHandle(h);
        InterlockedIncrement(&sends_ended);
    }

    free(buf);

    return 0;
}

// Windows keeps a file open after it has been written, for what it has of it in memory. If there's nothing left
// to write, it closes the file when it's deleted, while the driver is changing its size.
static DWORD WINAPI write_and_delete(void* p) {
    char data[20000];

    memset(data, 'x', sizeof(data));

    while (!churn_stop) {
        wchar_t path[300];
        DWORD n;
        HANDLE h;

        swprintf(path, 300, L"%ls\\file%u", churn_dir, (unsigned)(uintptr_t)p);
        h = CreateFileW(path, GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS, 0, NULL);

        if (h == INVALID_HANDLE_VALUE || !WriteFile(h, data, sizeof(data), &n, NULL) || !FlushFileBuffers(h))
            die("writing beside the send");

        CloseHandle(h);

        if (!DeleteFileW(path))
            die("deleting beside the send");

        InterlockedIncrement(&files_deleted);
    }

    return 0;
}

static DWORD WINAPI commit_forever(void* p) {
    wchar_t name[] = L"\\\\.\\X:";
    HANDLE h;

    name[4] = *(const wchar_t*)p;
    h = open_path(name, GENERIC_READ | GENERIC_WRITE, OPEN_EXISTING);

    while (!churn_stop) {
        if (!FlushFileBuffers(h))
            die("flushing the volume");

        InterlockedIncrement(&commits_done);
        Sleep(1);
    }

    CloseHandle(h);

    return 0;
}

// Files are deleted and the volume is committed while a subvolume is sent again and again. If one of them
// stops making progress for a minute, the volume hangs.
int run_sendclose(int argc, wchar_t** argv) {
    HANDLE threads[5];
    int seconds = _wtoi(argv[2]), quiet = 0;
    LONG last[3] = { 0 };

    enable_manage_volume();
    churn_dir = argv[0];

    threads[0] = CreateThread(NULL, 0, send_forever, argv[1], 0, NULL);
    threads[1] = CreateThread(NULL, 0, commit_forever, argv[1], 0, NULL);

    for (int i = 2; i < 5; i++)
        threads[i] = CreateThread(NULL, 0, write_and_delete, (void*)(uintptr_t)i, 0, NULL);

    for (int i = 0; i < seconds || quiet; i++) {
        LONG now[3];

        Sleep(1000);
        now[0] = sends_ended;
        now[1] = files_deleted;
        now[2] = commits_done;

        quiet = now[1] == last[1] || now[2] == last[2] ? quiet + 1 : 0;
        memcpy(last, now, sizeof(last));

        if (quiet == 60) {
            printf("FAIL the volume hangs after %d s: %ld sends, %ld files deleted, %ld commits\n", i - 59, now[0],
                   now[1], now[2]);
            fflush(stdout);
            TerminateProcess(GetCurrentProcess(), 1);
        }
    }

    churn_stop = 1;
    WaitForMultipleObjects(ARRAYSIZE(threads), threads, TRUE, INFINITE);

    printf("SENDCLOSE sends=%ld deleted=%ld commits=%ld\nSENDCLOSE_OK\n", sends_ended, files_deleted, commits_done);

    return 0;
}

int run_senddismount(int argc, wchar_t** argv) {
    uint8_t* buf = malloc(1 << 20);
    NTSTATUS status, again;
    HANDLE h;
    ULONG n;

    enable_manage_volume();

    h = open_path(argv[1], FILE_READ_ATTRIBUTES, OPEN_EXISTING);

    check(start_send(h, 0, NULL), "FSCTL_BTRFS_SEND_SUBVOL");
    check(read_send(h, buf, 5000, &n), "FSCTL_BTRFS_READ_SEND_BUFFER"); // the driver has more data and is waiting
    dismount(argv[0]);

    // h still refers to the old volume
    status = read_send(h, buf, 1 << 20, &n);
    again = start_send(h, 0, NULL);

    printf("SENDDISMOUNT read=%08lx start=%08lx\n", (unsigned long)status, (unsigned long)again);

    if (status >= 0 || status == STATUS_END_OF_FILE) {
        printf("FAIL the send goes on after the dismount, or looks complete\n");

        return 1;
    }

    if (again >= 0) {
        printf("FAIL a send starts on the dismounted volume\n");

        return 1;
    }

    CloseHandle(h);
    printf("SENDDISMOUNT_OK\n");

    return 0;
}

int run_sendcancel(int argc, wchar_t** argv) {
    const wchar_t* subvol = argv[0];
    int times = _wtoi(argv[1]);
    uint8_t* buf = malloc(1 << 20);
    LONG before = 0, after;

    enable_manage_volume();

    // a few extra times before we start counting, for anything that's only allocated once
    for (int i = -3; i < times; i++) {
        HANDLE h = open_path(subvol, FILE_READ_ATTRIBUTES, OPEN_EXISTING);
        ULONG n;

        if (!i)
            before = nonpaged_pieces();

        check(start_send(h, 0, NULL), "FSCTL_BTRFS_SEND_SUBVOL");

        if (start_send(h, 0, NULL) != STATUS_DEVICE_NOT_READY) {
            printf("FAIL a second send with the same handle isn't refused\n");

            return 1;
        }

        if (SetFileAttributesW(subvol, FILE_ATTRIBUTE_NORMAL)) {
            printf("FAIL the subvolume was made writable while it was sent\n");

            return 1;
        }

        // Closes the handle immediately, while the driver is filling its buffer, or later on.
        if (i % 3 == 1)
            check(read_send(h, buf, 5000, &n), "FSCTL_BTRFS_READ_SEND_BUFFER");
        else if (i % 3 == 2)
            check(read_send(h, buf, 1 << 20, &n), "FSCTL_BTRFS_READ_SEND_BUFFER");

        CloseHandle(h);
    }

    after = nonpaged_pieces();

    printf("SENDCANCEL allocations=%ld to %ld\n", before, after);

    if (after - before > times / 2) {
        printf("FAIL the driver's nonpaged memory grows\n");

        return 1;
    }

    if (!SetFileAttributesW(subvol, FILE_ATTRIBUTE_NORMAL))
        die("making the subvolume writable after the sends");

    printf("SENDCANCEL_OK\n");

    return 0;
}

int run_sendlong(int argc, wchar_t** argv) {
    const ULONG size = 1 << 20;
    uint8_t* buf = malloc(size);
    NTSTATUS status;
    HANDLE h;
    ULONG n;

    enable_manage_volume();

    h = open_path(argv[0], FILE_READ_ATTRIBUTES, OPEN_EXISTING);

    check(start_send(h, 0, NULL), "FSCTL_BTRFS_SEND_SUBVOL");

    do {
        status = read_send(h, buf, size, &n);
    } while (status >= 0);

    CloseHandle(h);
    free(buf);

    if (status != STATUS_NAME_TOO_LONG) {
        printf("FAIL sending a path that's too long ends with %08lx\n", (unsigned long)status);

        return 1;
    }

    printf("SENDLONG_OK\n");

    return 0;
}
