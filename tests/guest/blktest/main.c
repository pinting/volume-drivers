// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Block-level data integrity exerciser for the WinLUKS integration tests (runs in the Windows VM).
//
//   blktest run <device> <seed> <epochs> <ios> <threads> <max_sectors> <trims> <acklog|-> <map_out|-> [flags]
//       Epoch e (1..epochs) writes up to <ios> non-overlapping random extents of 1..max_sectors
//       sectors with generation e (the content of every 512-byte unit is a function of seed, unit
//       and generation), from <threads> threads at once through one overlapped handle, while the
//       same threads read back and check extents the epoch doesn't touch. Then up to <trims>
//       random extents are TRIMmed (their content becomes undefined), the volume is flushed and
//       "E <e>" is appended to acklog (write-through + flush, on another volume).
//       The schedule depends only on seed and the device geometry: Schedule.Replay() in tests/internal/common/pattern
//       recomputes it, so after a power cut the host knows what every unit may contain.
//       Flags: --verify-start  check the whole device against generation 0 first
//              --verify-end    check the whole device at the end
//              --no-flush      don't flush after each epoch (acklog is then meaningless)
//              --fresh         the initial content is unknown (e.g. there was a filesystem):
//                              only units written by this run are checked
//       map_out gets the final generation of every unit, run-length encoded: "start count gen"
//       (gen 4294967295: trimmed, content undefined).
//
//   blktest verify <device> <seed> <map_in>
//       Checks the whole device against a map.
//
//   blktest edge <device>
//       Bounds and alignment: the last sector is readable and writable; I/O past the end, across
//       the end, at an offset or with a length that isn't a multiple of the sector size fails.
//       Buffers at odd addresses (1, 3, 8, 16, 511 bytes past a page, spanning pages): a write
//       or read either fails cleanly or moves exactly the right bytes. Single 16 and 64 MiB
//       transfers (more than the lower disk takes in one request) read back what was written.
//       Everything written is restored.
//
//   blktest info <device>
//       Prints the size and sector size.
//
//   blktest trim <device> <offset> <length> <flags>
//       One TRIM request (DSM flags in hex, e.g. 0 or 40000000 if it doesn't have to return zeroes); prints
//       TRIM_OK or TRIM_FAILED <error>.
//
//   blktest hold <device> <seconds> [ro]
//       Opens the device for reading and writing (or only reading), sharing both, without
//       locking it, prints HOLDING and keeps the handle for <seconds>: a program with the raw
//       volume open, as safe removal and close must see it.
//
//   blktest bench <device> <MiB> <block KiB> <queue depth> [random]
//       Writes, then reads, the first <MiB> MiB in <block KiB> requests with <queue depth> in
//       flight (sequentially, or at random block-aligned offsets) and prints MB/s. Destroys data.
//
//   blktest region <device> <seed> <gen> write|check <offset> <length>
//       Writes (and flushes), or checks, generation <gen> over the bytes [offset, offset+length)
//       only, with no model of the rest of the device: for devices too big for "run" (TiBs).
//
// <device> is \\.\X: or \\?\GLOBALROOT\Device\WinLuksVolumeN. It is locked and dismounted first.
// Exit code 0 means success; anything else is a failure, explained on stdout.
// The generators must stay in sync with tests/internal/common/pattern.

#include "blktest.h"
#include <stdarg.h>

uint64_t seed;

static volatile LONG failures;
static CRITICAL_SECTION print_lock;

void* allocate(size_t size) {
    void* data = VirtualAlloc(NULL, size, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    if (!data)
        die("alloc");

    return data;
}

void* allocate_array(uint64_t count, size_t size) {
    void* data = calloc(count, size);

    if (!data)
        die("alloc");

    return data;
}

HANDLE create_event(bool manual) {
    HANDLE event = CreateEventW(NULL, manual, FALSE, NULL);

    if (!event)
        die("CreateEvent");

    return event;
}

void die(const char* what) {
    printf("FATAL %s: error %lu\n", what, GetLastError());
    fflush(stdout);
    ExitProcess(2);
}

static void print(const char* prefix, const char* format, va_list arguments) {
    EnterCriticalSection(&print_lock);
    fputs(prefix, stdout);
    vprintf(format, arguments);
    fflush(stdout);
    LeaveCriticalSection(&print_lock);
}

void report(const char* format, ...) {
    va_list arguments;

    va_start(arguments, format);
    print("", format, arguments);
    va_end(arguments);
}

void fail(const char* format, ...) {
    va_list arguments;

    if (InterlockedIncrement(&failures) > 50)
        return;

    va_start(arguments, format);
    print("FAIL ", format, arguments);
    va_end(arguments);
}

void count_failure(void) {
    InterlockedIncrement(&failures);
}

LONG get_failures(void) {
    return failures;
}

int finish(void) {
    printf("BLKTEST_%s failures=%ld\n", failures ? "BAD" : "OK", failures);

    return failures ? 1 : 0;
}

static uint64_t parse(const wchar_t* number) {
    return _wcstoui64(number, NULL, 10);
}

static bool parse_flags(int count, wchar_t** flags, run_options* options) {
    for (int i = 0; i < count; i++) {
        if (!wcscmp(flags[i], L"--verify-start"))
            options->verify_start = true;
        else if (!wcscmp(flags[i], L"--verify-end"))
            options->verify_end = true;
        else if (!wcscmp(flags[i], L"--no-flush"))
            options->flush = false;
        else if (!wcscmp(flags[i], L"--fresh"))
            options->fresh = true;
        else {
            printf("unknown flag %ls\n", flags[i]);

            return false;
        }
    }

    if (options->fresh && options->verify_start) {
        printf("--fresh and --verify-start contradict each other\n");

        return false;
    }

    return true;
}

static int parse_run(int argc, wchar_t** argv) {
    run_options options = {
        .path = argv[2],
        .epochs = (uint32_t)parse(argv[4]),
        .writes = (LONG)parse(argv[5]),
        .threads = _wtoi(argv[6]),
        .max_sectors = (uint32_t)parse(argv[7]),
        .trims = (LONG)parse(argv[8]),
        .log = argv[9],
        .map = argv[10],
        .flush = true,
    };

    seed = parse(argv[3]);

    if (!parse_flags(argc - 11, argv + 11, &options))
        return USAGE;

    if (options.threads < 1 || options.threads > MAXIMUM_WAIT_OBJECTS || options.max_sectors < 1 ||
        options.writes < 1) {
        printf("bad arguments\n");

        return USAGE;
    }

    return run(&options);
}

static int verify(const wchar_t* path, const wchar_t* map) {
    open_device(path);
    create_model(0);
    read_map(map);
    verify_device(find_newest(), "map");

    return finish();
}

static int print_info(const wchar_t* path) {
    open_device(path);
    printf("SIZE %llu SECTOR %lu\n", device.size, device.sector_size);

    return 0;
}

int wmain(int argc, wchar_t** argv) {
    const wchar_t* command = argc > 1 ? argv[1] : L"";

    setvbuf(stdout, NULL, _IOFBF, 1 << 16);
    InitializeCriticalSection(&print_lock);

    if (argc >= 11 && !wcscmp(command, L"run"))
        return parse_run(argc, argv);

    if (argc == 5 && !wcscmp(command, L"verify")) {
        seed = parse(argv[3]);

        return verify(argv[2], argv[4]);
    }

    if (argc == 3 && !wcscmp(command, L"edge"))
        return check_edges(argv[2]);

    if (argc == 3 && !wcscmp(command, L"info"))
        return print_info(argv[2]);

    if (argc == 6 && !wcscmp(command, L"trim"))
        return trim(argv[2], parse(argv[3]), parse(argv[4]), (DWORD)wcstoul(argv[5], NULL, 16));

    if ((argc == 4 || argc == 5) && !wcscmp(command, L"hold"))
        return hold(argv[2], (DWORD)parse(argv[3]), argc == 5 && !wcscmp(argv[4], L"ro"));

    if ((argc == 6 || argc == 7) && !wcscmp(command, L"bench"))
        return measure(argv[2], parse(argv[3]), (DWORD)parse(argv[4]), (int)parse(argv[5]),
                       argc == 7 && !wcscmp(argv[6], L"random"));

    if (argc == 8 && !wcscmp(command, L"region") && (!wcscmp(argv[5], L"write") || !wcscmp(argv[5], L"check"))) {
        seed = parse(argv[3]);

        return use_region(argv[2], parse(argv[4]), !wcscmp(argv[5], L"write"), parse(argv[6]), parse(argv[7]));
    }

    printf("usage: see blktest/main.c\n");

    return USAGE;
}
