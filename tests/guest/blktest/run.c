// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// The run command, which does random writes and TRIMs in epochs.

#include "blktest.h"

typedef struct {
    int number;
    uint32_t max_sectors;
    uint8_t* written;
    uint8_t* read;
    HANDLE event; // for its I/O
    HANDLE start;
    HANDLE done;
} worker;

static schedule plan;
static uint32_t epoch;
static volatile LONG next_write;
static volatile LONG64 bytes_written, bytes_checked, reads;
static volatile bool over;

static void write_extent(worker* w, const extent* e) {
    DWORD size = e->count * device.sector_size;

    fill_units(w->written, e->start * device.sector_units, (uint64_t)e->count * device.sector_units, epoch);

    if (do_io(true, e->start * device.sector_size, w->written, size, w->event))
        InterlockedAdd64(&bytes_written, size);
}

// Reads an extent that isn't used by this epoch, and compares it with the model.
static void check_extent(worker* w, rng_t* random) {
    extent e = choose_extent(random, w->max_sectors);
    DWORD size = e.count * device.sector_size;

    if (is_busy(&plan, e) || !do_io(false, e.start * device.sector_size, w->read, size, w->event))
        return;

    check_units(w->read, e.start * device.sector_units, (uint64_t)e.count * device.sector_units, epoch,
                "concurrent read");

    InterlockedAdd64(&bytes_checked, size);
    InterlockedIncrement64(&reads);
}

static DWORD WINAPI run_worker(void* p) {
    worker* w = p;
    rng_t random;

    rng_init(&random, seed, 1000000 + (uint64_t)w->number); // use a stream that's different from those of the epochs

    for (;;) {
        LONG i;

        WaitForSingleObject(w->start, INFINITE);

        if (over)
            return 0;

        while ((i = InterlockedIncrement(&next_write) - 1) < plan.write_count) {
            write_extent(w, &plan.writes[i]);

            if (rng_next(&random) & 1)
                check_extent(w, &random);
        }

        SetEvent(w->done);
    }
}

static HANDLE start_worker(worker* w, int number, uint32_t max_sectors) {
    HANDLE thread;

    w->number = number;
    w->max_sectors = max_sectors;
    w->written = allocate((size_t)max_sectors * device.sector_size);
    w->read = allocate((size_t)max_sectors * device.sector_size);
    w->event = create_event(true);
    w->start = create_event(false);
    w->done = create_event(false);

    thread = CreateThread(NULL, 0, run_worker, w, 0, NULL);

    if (!thread)
        die("CreateThread");

    return thread;
}

static HANDLE create_log(const wchar_t* path) {
    HANDLE h;

    if (!wcscmp(path, L"-"))
        return NULL;

    h = CreateFileW(path, GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS, FILE_FLAG_WRITE_THROUGH, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("open acklog");

    return h;
}

static void acknowledge(HANDLE log) {
    char line[32];
    DWORD size = (DWORD)sprintf(line, "E %u\r\n", epoch), done;

    if (!WriteFile(log, line, size, &done, NULL) || done != size || !FlushFileBuffers(log))
        die("write acklog");
}

static void trim_extents(void) {
    for (LONG i = 0; i < plan.trim_count; i++) {
        const extent* e = &plan.trims[i];

        // This can fail if discards aren't allowed. Either way the contents are undefined, so we
        // don't ask for zeroes.
        trim_range(device.handle, e->start * device.sector_size, (uint64_t)e->count * device.sector_size,
                   DEVICE_DSM_FLAG_TRIM_BYPASS_RZAT);

        set_generation(e, TRIMMED);
    }
}

// Returns whether there were no errors.
static bool run_epoch(worker* workers, const run_options* options) {
    HANDLE done[MAXIMUM_WAIT_OBJECTS];
    LONG before = get_failures();

    plan_epoch(&plan, epoch, options);

    next_write = 0;

    for (int i = 0; i < options->threads; i++) {
        done[i] = workers[i].done;
        SetEvent(workers[i].start);
    }

    WaitForMultipleObjects(options->threads, done, TRUE, INFINITE);

    // only update the model once all writes of the epoch have completed
    for (LONG i = 0; i < plan.write_count; i++)
        set_generation(&plan.writes[i], epoch);

    trim_extents();

    if (options->flush)
        flush_device();

    return get_failures() == before;
}

static void report_epoch(ULONGLONG start) {
    report("EPOCH %u done: %ld writes, %ld trims, %lld MiB written, %lld MiB verified (%lld reads), %llu s\n", epoch,
           plan.write_count, plan.trim_count, bytes_written >> 20, bytes_checked >> 20, reads,
           (GetTickCount64() - start) / 1000);
}

static void run_epochs(const run_options* options) {
    worker workers[MAXIMUM_WAIT_OBJECTS];
    HANDLE threads[MAXIMUM_WAIT_OBJECTS], log = create_log(options->log);
    ULONGLONG start = GetTickCount64();

    for (int i = 0; i < options->threads; i++)
        threads[i] = start_worker(&workers[i], i, options->max_sectors);

    for (epoch = 1; epoch <= options->epochs; epoch++) {
        // if there was an error, don't acknowledge the epoch and stop
        if (!run_epoch(workers, options)) {
            report("EPOCH %u FAILED: stopping\n", epoch);

            break;
        }

        if (options->flush && log)
            acknowledge(log);

        if (epoch % 10 == 0 || epoch == options->epochs)
            report_epoch(start);
    }

    over = true;

    for (int i = 0; i < options->threads; i++)
        SetEvent(workers[i].start);

    WaitForMultipleObjects(options->threads, threads, TRUE, INFINITE);

    if (log)
        CloseHandle(log);
}

int run(const run_options* given) {
    run_options options = *given;

    open_device(options.path);

    options.max_sectors = (uint32_t)min(options.max_sectors, device.sectors);

    create_model(options.fresh ? TRIMMED : 0);
    create_schedule(&plan, &options);
    report("INFO %llu bytes, %lu-byte sectors, %d threads\n", device.size, device.sector_size, options.threads);

    if (options.verify_start)
        verify_device(0, "start");

    run_epochs(&options);

    if (options.verify_end)
        verify_device(epoch, "end");

    if (wcscmp(options.map, L"-"))
        write_map(options.map);

    return finish();
}
