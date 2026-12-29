// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "e4test.h"

static const struct {
    const wchar_t* name;
    int64_t changed;
    uint32_t changed_nsec;
    int64_t created;
    uint32_t created_nsec;
} cases[] = {
    { L"t_pre1970", -616896000LL, 123456700, -1000000000LL, 987654300 }, // 1950 and 1938
    { L"t_1902", -2140000000LL, 500000000, -2100000000LL, 100000000 }, // 1902
    { L"t_2050", 2524608000LL, 111222300, 2500000000LL, 444555600 }, // 2050
    { L"t_2106", 4300000000LL, 777888900, 4294967296LL, 200 }, // after 2^32
    { L"t_2445", 15000000000LL, 999999900, 14900000000LL, 100 }, // about 2445
};

static LARGE_INTEGER to_nt(int64_t seconds, uint32_t nsec) {
    return (LARGE_INTEGER){ .QuadPart = (seconds + 11644473600LL) * 10000000LL + nsec / 100 };
}

int run_times(int argc, wchar_t** argv) {
    for (size_t i = 0; i < ARRAYSIZE(cases); i++) {
        wchar_t path[PATH_SIZE];
        HANDLE h = open_file(join(path, argv[0], cases[i].name), GENERIC_READ | GENERIC_WRITE, 0, CREATE_ALWAYS, 0);
        FILE_BASIC_INFO want = { 0 }, got = { 0 };
        IO_STATUS_BLOCK iosb;

        want.CreationTime = to_nt(cases[i].created, cases[i].created_nsec);
        want.LastWriteTime = want.LastAccessTime = to_nt(cases[i].changed, cases[i].changed_nsec);

        check(NtSetInformationFile(h, &iosb, &want, sizeof(want), INFO_BASIC), "set FileBasicInformation");
        check(NtQueryInformationFile(h, &iosb, &got, sizeof(got), INFO_BASIC), "query FileBasicInformation");
        CloseHandle(h);

        if (got.LastWriteTime.QuadPart != want.LastWriteTime.QuadPart)
            fail("%ls mtime got=%lld want=%lld", cases[i].name, got.LastWriteTime.QuadPart,
                 want.LastWriteTime.QuadPart);

        printf("TIME %ls mtime=%lld crtime=%lld\n", cases[i].name, got.LastWriteTime.QuadPart,
               got.CreationTime.QuadPart);
    }

    printf("TIMES_OK\n");

    return 0;
}
