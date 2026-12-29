// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Counts the handles that other programs have for files on a volume.

#include "fsx.h"

typedef struct {
    PVOID Object;
    ULONG_PTR UniqueProcessId;
    ULONG_PTR HandleValue;
    ULONG GrantedAccess;
    USHORT CreatorBackTraceIndex;
    USHORT ObjectTypeIndex;
    ULONG HandleAttributes;
    ULONG Reserved;
} handle_entry;

typedef struct {
    ULONG_PTR NumberOfHandles;
    ULONG_PTR Reserved;
    handle_entry Handles[1];
} handle_list;

typedef struct {
    HANDLE h;
    wchar_t path[1024];
    DWORD length;
} path_query;

static int find_processes(const wchar_t* image, DWORD* ids, int max) {
    HANDLE snapshot = CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0);
    PROCESSENTRY32W process = { .dwSize = sizeof(process) };
    int count = 0;

    if (snapshot == INVALID_HANDLE_VALUE)
        die("listing the processes");

    for (BOOL more = Process32FirstW(snapshot, &process); more && count < max;
         more = Process32NextW(snapshot, &process))
        if (!_wcsicmp(process.szExeFile, image))
            ids[count++] = process.th32ProcessID;

    CloseHandle(snapshot);

    return count;
}

static handle_list* list_handles(void) {
    handle_list* list = NULL;

    for (ULONG size = 1 << 20;; size *= 2) {
        NTSTATUS status;

        list = realloc(list, size);

        if (!list)
            die("out of memory");

        // SystemExtendedHandleInformation
        status = NtQuerySystemInformation((SYSTEM_INFORMATION_CLASS)64, list, size, NULL);

        if (status >= 0)
            return list;

        if (status != (NTSTATUS)0xC0000004) { // STATUS_INFO_LENGTH_MISMATCH
            printf("NtQuerySystemInformation: %08lx\n", (unsigned long)status);
            exit(1);
        }
    }
}

// Finds the object type index for files, by looking for a file handle of our own in the list.
static USHORT find_file_type(const handle_list* list, HANDLE own) {
    for (ULONG_PTR i = 0; i < list->NumberOfHandles; i++) {
        const handle_entry* entry = &list->Handles[i];

        if (entry->UniqueProcessId == GetCurrentProcessId() && (HANDLE)entry->HandleValue == own)
            return entry->ObjectTypeIndex;
    }

    die("finding the type of files");

    return 0;
}

static DWORD WINAPI ask_for_path(void* p) {
    path_query* q = p;

    if (GetFileType(q->h) == FILE_TYPE_DISK)
        q->length = GetFinalPathNameByHandleW(q->h, q->path, ARRAYSIZE(q->path), VOLUME_NAME_DOS);

    return 0;
}

// GetFinalPathNameByHandle can block for some handles, such as synchronous pipes, so we call it on
// another thread. If this gets stuck we abandon it, along with its request and handle.
static bool is_on_volume(HANDLE h, const wchar_t* prefix, DWORD process) {
    path_query* q = calloc(1, sizeof(*q));
    HANDLE thread;
    bool found;

    if (!q)
        die("out of memory");

    q->h = h;
    thread = CreateThread(NULL, 0, ask_for_path, q, 0, NULL);

    if (!thread || WaitForSingleObject(thread, 200) != WAIT_OBJECT_0)
        return false;

    found = q->length > 0 && q->length < ARRAYSIZE(q->path) && !_wcsnicmp(q->path, prefix, wcslen(prefix));

    if (found)
        printf("%lu: %ls\n", process, q->path);

    CloseHandle(thread);
    CloseHandle(h);
    free(q);

    return found;
}

static unsigned count_handles(const handle_list* list, DWORD process, USHORT file_type, const wchar_t* prefix) {
    HANDLE source = OpenProcess(PROCESS_DUP_HANDLE, FALSE, process);
    unsigned count = 0;

    if (!source) {
        printf("can't open process %lu: %lu\n", process, GetLastError());

        return 0;
    }

    for (ULONG_PTR i = 0; i < list->NumberOfHandles; i++) {
        const handle_entry* entry = &list->Handles[i];
        HANDLE copy;

        if (entry->UniqueProcessId != process || entry->ObjectTypeIndex != file_type)
            continue;

        if (DuplicateHandle(source, (HANDLE)entry->HandleValue, GetCurrentProcess(), &copy, 0, FALSE,
                            DUPLICATE_SAME_ACCESS))
            count += is_on_volume(copy, prefix, process);
    }

    CloseHandle(source);

    return count;
}

int run_handles(int argc, wchar_t** argv) {
    wchar_t prefix[] = L"\\\\?\\X:\\";
    DWORD processes[64];
    int process_count;
    unsigned count = 0;
    USHORT file_type;
    handle_list* list;
    HANDLE own;

    enable_privilege(SE_DEBUG_NAME);

    prefix[4] = argv[1][0];
    process_count = find_processes(argv[0], processes, ARRAYSIZE(processes));
    own = CreateFileW(L"NUL", GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);
    list = list_handles();
    file_type = find_file_type(list, own);

    for (int i = 0; i < process_count; i++)
        count += count_handles(list, processes[i], file_type, prefix);

    printf("HANDLES %u\n", count);
    TerminateProcess(GetCurrentProcess(), 0); // don't wait for threads that are stuck

    return 0;
}
