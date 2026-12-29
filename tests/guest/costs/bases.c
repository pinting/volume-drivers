// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "costs.h"
#include <psapi.h>

// Windows only returns the addresses to programs with SeDebugPrivilege.
static void enable_debug_privilege(void) {
    TOKEN_PRIVILEGES privileges = { .PrivilegeCount = 1 };
    HANDLE token;

    if (!OpenProcessToken(GetCurrentProcess(), TOKEN_ADJUST_PRIVILEGES, &token))
        fail("opening the token");

    LookupPrivilegeValueA(NULL, "SeDebugPrivilege", &privileges.Privileges[0].Luid);
    privileges.Privileges[0].Attributes = SE_PRIVILEGE_ENABLED;
    AdjustTokenPrivileges(token, FALSE, &privileges, 0, NULL, NULL);
    CloseHandle(token);
}

void print_bases(void) {
    static void* bases[2048];
    char name[MAX_PATH];
    DWORD size;

    enable_debug_privilege();

    if (!EnumDeviceDrivers(bases, sizeof(bases), &size))
        fail("listing the drivers");

    for (DWORD i = 0; i < size / sizeof(void*); i++) {
        if (GetDeviceDriverBaseNameA(bases[i], name, sizeof(name)))
            printf("BASE %p %s\n", bases[i], name);
    }
}
