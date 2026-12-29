// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Commands for the devices of a filesystem.

#include "btrtest.h"

int run_scrub(int argc, wchar_t** argv) {
    const wchar_t* letter = argv[0];
    const ULONG len = 1 << 20;
    btrfs_query_scrub* q = calloc(1, len);
    HANDLE h = open_root(letter);
    unsigned int recovered = 0, count = 0;

    check(ctl(h, FSCTL_BTRFS_START_SCRUB, NULL, 0, NULL, 0), "FSCTL_BTRFS_START_SCRUB");

    for (;;) {
        check(ctl(h, FSCTL_BTRFS_QUERY_SCRUB, NULL, 0, q, len), "FSCTL_BTRFS_QUERY_SCRUB");

        if (q->status == BTRFS_SCRUB_STOPPED)
            break;

        Sleep(200);
    }

    check(q->error, "scrub");

    for (btrfs_scrub_error* e = &q->errors; count < q->num_errors;
         e = (btrfs_scrub_error*)((uint8_t*)e + e->next_entry)) {
        count++;
        recovered += e->recovered != 0;

        printf("%s error at %llx: %s\n", e->is_metadata ? "metadata" : "data", (unsigned long long)e->address,
               e->recovered ? "recovered" : "not recovered");

        if (!e->next_entry)
            break;
    }

    printf("SCRUB errors=%lu recovered=%u\nSCRUB_OK\n", (unsigned long)q->num_errors, recovered);

    return 0;
}

int run_devices(int argc, wchar_t** argv) {
    const wchar_t* letter = argv[0];
    const ULONG len = 1 << 16;
    uint8_t* buf = calloc(1, len);
    HANDLE h = open_root(letter);

    check(ctl(h, FSCTL_BTRFS_GET_DEVICES, NULL, 0, buf, len), "FSCTL_BTRFS_GET_DEVICES");

    for (btrfs_device* d = (btrfs_device*)buf;; d = (btrfs_device*)((uint8_t*)d + d->next_entry)) {
        printf("DEVICE id=%llu size=%llu max=%llu disk=%lu missing=%d\n", (unsigned long long)d->dev_id,
               (unsigned long long)d->size, (unsigned long long)d->max_size, (unsigned long)d->device_number,
               d->missing != 0);

        if (!d->next_entry)
            break;
    }

    if (!ctl(h, FSCTL_BTRFS_GET_USAGE, NULL, 0, buf, len)) {
        for (btrfs_usage* u = (btrfs_usage*)buf;; u = (btrfs_usage*)((uint8_t*)u + u->next_entry)) {
            printf("USAGE type=%llx size=%llu used=%llu", (unsigned long long)u->type, (unsigned long long)u->size,
                   (unsigned long long)u->used);

            for (uint64_t i = 0; i < u->num_devices; i++) {
                printf(" %llu:%llu", (unsigned long long)u->devices[i].dev_id, (unsigned long long)u->devices[i].alloc);
            }

            printf("\n");

            if (!u->next_entry)
                break;
        }
    }

    printf("DEVICES_OK\n");

    return 0;
}

int run_usage(int argc, wchar_t** argv) {
    const wchar_t* letter = argv[0];
    uint8_t* buf = calloc(1, 1 << 16);
    btrfs_usage* u = (btrfs_usage*)buf;

    check(ctl(open_root(letter), FSCTL_BTRFS_GET_USAGE, NULL, 0, buf, 1 << 16), "FSCTL_BTRFS_GET_USAGE");
    printf("USAGE");

    for (;; u = (btrfs_usage*)((uint8_t*)u + u->next_entry)) {
        uint64_t sum = 0, copies = u->type & 0x70 ? 2 : 1; // BLOCK_FLAG_RAID1, _DUPLICATE and _RAID10

        for (uint64_t d = 0; d < u->num_devices; d++)
            sum += u->devices[d].alloc;

        printf(" type=%llx size=%llu disks=%llu sum=%llu;", (unsigned long long)u->type, (unsigned long long)u->size,
               (unsigned long long)u->num_devices, (unsigned long long)sum);

        // a chunk on three devices might not divide evenly
        if (sum > u->size * copies || sum + 65536 * 64 < u->size * copies)
            faults++;

        if (!u->next_entry)
            break;
    }

    printf("\n");

    if (faults)
        return 1;

    printf("USAGE_OK\n");

    return 0;
}

int run_adddev(int argc, wchar_t** argv) {
    const wchar_t* letter = argv[0];
    const wchar_t* disk = argv[1];
    wchar_t path[40];
    HANDLE d, h;

    enable_manage_volume();
    swprintf(path, 40, L"\\\\.\\PhysicalDrive%ls", disk);

    d = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0,
                    NULL);

    if (d == INVALID_HANDLE_VALUE)
        die("opening the disk");

    h = open_root(letter);

    check(ctl(h, FSCTL_BTRFS_ADD_DEVICE, &d, sizeof(d), NULL, 0), "FSCTL_BTRFS_ADD_DEVICE");
    printf("ADDDEV_OK\n");

    return 0;
}

int run_rmdev(int argc, wchar_t** argv) {
    const wchar_t* letter = argv[0];
    uint64_t id = _wcstoui64(argv[1], NULL, 10);
    bool stop = argc >= 3 && !wcscmp(argv[2], L"stop");
    HANDLE h = open_root(letter);

    check(ctl(h, FSCTL_BTRFS_REMOVE_DEVICE, &id, sizeof(id), NULL, 0), "FSCTL_BTRFS_REMOVE_DEVICE");
    printf("RMDEV status=%08lx\nRMDEV_OK\n", (unsigned long)wait_balance(h, stop));

    return 0;
}

int run_resize(int argc, wchar_t** argv) {
    const wchar_t* letter = argv[0];
    uint64_t id = _wcstoui64(argv[1], NULL, 10);
    uint64_t size = _wcstoui64(argv[2], NULL, 10);
    HANDLE h = open_root(letter);
    btrfs_resize r = { .device = id, .size = size };
    NTSTATUS status = ctl(h, FSCTL_BTRFS_RESIZE, &r, sizeof(r), NULL, 0);

    if (status == STATUS_MORE_PROCESSING_REQUIRED) // everything beyond the new end is being moved
        status = wait_balance(h, false);

    printf("RESIZE status=%08lx\nRESIZE_OK\n", (unsigned long)status);

    return 0;
}

int run_flush(int argc, wchar_t** argv) {
    HANDLE volume = open_volume(argv[0]);

    printf("FLUSH error=%lu\nFLUSH_OK\n", FlushFileBuffers(volume) ? 0 : GetLastError());
    CloseHandle(volume);

    return 0;
}

static void stop_scrub(HANDLE h) {
    btrfs_query_scrub* scrub = calloc(1, 1 << 20);

    check(ctl(h, FSCTL_BTRFS_STOP_SCRUB, NULL, 0, NULL, 0), "FSCTL_BTRFS_STOP_SCRUB");

    do {
        Sleep(100);
        check(ctl(h, FSCTL_BTRFS_QUERY_SCRUB, NULL, 0, scrub, 1 << 20), "FSCTL_BTRFS_QUERY_SCRUB");
    } while (scrub->status != BTRFS_SCRUB_STOPPED);

    free(scrub);
}

static void start_paused_balance(HANDLE h) {
    btrfs_start_balance b = { 0 };
    NTSTATUS status;

    for (int i = 0; i < 3; i++)
        b.opts[i].flags = BTRFS_BALANCE_OPTS_ENABLED;

    status = ctl(h, FSCTL_BTRFS_START_BALANCE, &b, sizeof(b), NULL, 0);

    for (int i = 0; i < 50 && status == STATUS_DEVICE_NOT_READY; i++) {
        Sleep(100); // the thread of the scrub is about to end

        status = ctl(h, FSCTL_BTRFS_START_BALANCE, &b, sizeof(b), NULL, 0);
    }

    check(status, "FSCTL_BTRFS_START_BALANCE");
    check(ctl(h, FSCTL_BTRFS_PAUSE_BALANCE, NULL, 0, NULL, 0), "FSCTL_BTRFS_PAUSE_BALANCE");
}

// We pause the scrub and the balance, so that they can't finish too early.
int run_busy(int argc, wchar_t** argv) {
    uint64_t id = _wcstoui64(argv[1], NULL, 10);
    btrfs_query_balance q;
    HANDLE h = open_root(argv[0]);
    NTSTATUS status;

    check(ctl(h, FSCTL_BTRFS_START_SCRUB, NULL, 0, NULL, 0), "FSCTL_BTRFS_START_SCRUB");
    check(ctl(h, FSCTL_BTRFS_PAUSE_SCRUB, NULL, 0, NULL, 0), "FSCTL_BTRFS_PAUSE_SCRUB");

    status = ctl(h, FSCTL_BTRFS_REMOVE_DEVICE, &id, sizeof(id), NULL, 0);

    if (status != STATUS_DEVICE_NOT_READY) {
        printf("FAIL removing a device during a scrub: %08lx\n", (unsigned long)status);

        return 1;
    }

    stop_scrub(h);
    start_paused_balance(h);
    dismount(argv[0]);

    // h still refers to the old volume
    status = ctl(h, FSCTL_BTRFS_QUERY_BALANCE, NULL, 0, &q, sizeof(q));

    if (status >= 0 && q.status & (BTRFS_BALANCE_RUNNING | BTRFS_BALANCE_PAUSED)) {
        printf("FAIL the dismounted volume's balance goes on\n");

        return 1;
    }

    printf("BUSY query=%08lx\nBUSY_OK\n", (unsigned long)status);

    return 0;
}
