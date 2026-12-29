// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Measures where WinExt4 spends its time while running a command.

#include "e4diag.h"

static void print_line(const char* what, uint64_t count, uint64_t ticks, uint64_t frequency) {
    double seconds = (double)ticks / (double)frequency;

    if (count)
        printf("%-24s %10llu %10.1f ms %9.1f us\n", what, count, seconds * 1e3, seconds * 1e6 / count);
}

static void print_lines(const char* const* names, const uint64_t* counts, const uint64_t* old_counts,
                        const uint64_t* ticks, const uint64_t* old_ticks, int count, uint64_t frequency) {
    for (int i = 0; i < count; i++)
        print_line(names[i], counts[i] - old_counts[i], ticks[i] - old_ticks[i], frequency);
}

static void print_changes(const winext4_stats* old, const winext4_stats* new) {
    static const char* const majors[WINEXT4_PERF_MAJORS] = {
        "CREATE", "CREATE_NAMED_PIPE", "CLOSE", "READ", "WRITE", "QUERY_INFORMATION", "SET_INFORMATION", "QUERY_EA",
        "SET_EA", "FLUSH_BUFFERS", "QUERY_VOLUME_INFORMATION", "SET_VOLUME_INFORMATION", "DIRECTORY_CONTROL",
        "FILE_SYSTEM_CONTROL", "DEVICE_CONTROL", "INTERNAL_DEVICE_CONTROL", "SHUTDOWN", "LOCK_CONTROL", "CLEANUP",
        "CREATE_MAILSLOT", "QUERY_SECURITY", "SET_SECURITY", "POWER", "SYSTEM_CONTROL", "DEVICE_CHANGE", "QUERY_QUOTA",
        "SET_QUOTA", "PNP",
    };
    static const char* const fast[] = { "fast read", "fast write", "fast query", "fast other" };
    static const char* const device[] = { "device read", "device write", "device flush" };
    static const char* const probes[] = {
        "probe 0", "probe 1", "probe 2", "probe 3", "probe 4", "probe 5", "probe 6", "probe 7",
    };
    uint64_t frequency = new->perf_freq;

    print_lines(majors, new->irp_count, old->irp_count, new->irp_ticks, old->irp_ticks, ARRAYSIZE(majors), frequency);
    print_lines(fast, new->fast_count, old->fast_count, new->fast_ticks, old->fast_ticks, ARRAYSIZE(fast), frequency);
    print_lines(device, new->dev_count, old->dev_count, new->dev_ticks, old->dev_ticks, ARRAYSIZE(device), frequency);

    print_lines(probes, new->probe_count, old->probe_count, new->probe_ticks, old->probe_ticks, ARRAYSIZE(probes),
                frequency);

    printf("device bytes read %llu, written %llu\n", new->dev_bytes[0] - old->dev_bytes[0],
           new->dev_bytes[1] - old->dev_bytes[1]);
}

// Returns the command line without "e4diag perf ". The name of the program might be in quotes.
static wchar_t* get_command(void) {
    wchar_t* command = GetCommandLineW();
    bool quoted = false;

    for (int words = 0; *command && words < 2;) {
        if (*command == L'"')
            quoted = !quoted;

        if (*command != L' ' || quoted) {
            command++;

            continue;
        }

        words++;

        while (*command == L' ')
            command++;
    }

    return command;
}

static bool run(wchar_t* command, DWORD* code) {
    STARTUPINFOW startup = { .cb = sizeof(startup) };
    PROCESS_INFORMATION process;

    if (!CreateProcessW(NULL, command, NULL, NULL, TRUE, 0, NULL, NULL, &startup, &process)) {
        fprintf(stderr, "can't run %ls: error %lu\n", command, GetLastError());

        return false;
    }

    WaitForSingleObject(process.hProcess, INFINITE);
    GetExitCodeProcess(process.hProcess, code);
    CloseHandle(process.hThread);
    CloseHandle(process.hProcess);

    return true;
}

int measure_command(void) {
    HANDLE driver = open_driver();
    winext4_stats old, new;
    LARGE_INTEGER frequency, start, end;
    DWORD code;

    if (!query_stats(driver, &old))
        return OTHER_ERROR;

    QueryPerformanceFrequency(&frequency);
    QueryPerformanceCounter(&start);

    if (!run(get_command(), &code))
        return OTHER_ERROR;

    QueryPerformanceCounter(&end);

    if (!query_stats(driver, &new))
        return OTHER_ERROR;

    CloseHandle(driver);

    printf("PERF wall %.1f ms, exit code %lu\n", (end.QuadPart - start.QuadPart) * 1e3 / frequency.QuadPart, code);
    printf("%-24s %10s %13s %12s\n", "what", "count", "total", "average");
    print_changes(&old, &new);

    return (int)code;
}
