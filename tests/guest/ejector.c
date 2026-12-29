// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Does "Safely remove" for the tests.
//
//     ejector <serial>
//         Finds the disk whose device instance ID contains <serial>, goes up to its removable ancestor (the USB device),
//         and asks PnP to eject it, as "Eject" in Explorer does.
//         Prints EJECT_OK, EJECT_VETOED <veto type> <veto name>, or EJECT_FAILED <cr>. If a volume has refused, it then
//         prints the processes that have files open on it.
//         Exit code: 0 if ejected, 1 if vetoed, 2 for other failures.

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winternl.h>
#include <cfgmgr32.h>
#include <stdio.h>
#include <stdlib.h>
#include <wchar.h>

#define DISK_CLASS L"{4d36e967-e325-11ce-bfc1-08002be10318}"
#define PRESENT_DISKS (CM_GETIDLIST_FILTER_CLASS | CM_GETIDLIST_FILTER_PRESENT)
#define PROCESS_IDS_USING_FILE 47 // FileProcessIdsUsingFileInformation

static GUID volume_guid = { 0x53f5630d, 0xb6bf, 0x11d0, { 0x94, 0xf2, 0x00, 0xa0, 0xc9, 0x1e, 0xfb, 0x8b } };

typedef struct {
    ULONG count;
    ULONG_PTR ids[256];
} process_ids;

// Returns a list of the device instance IDs of all disks, or NULL.
static wchar_t* list_disks(void) {
    wchar_t* list;
    ULONG length;

    if (CM_Get_Device_ID_List_SizeW(&length, DISK_CLASS, PRESENT_DISKS) != CR_SUCCESS)
        return NULL;

    list = calloc(length + 1, sizeof(wchar_t));

    if (!list || CM_Get_Device_ID_ListW(DISK_CLASS, list, length, PRESENT_DISKS) != CR_SUCCESS)
        return NULL;

    return list;
}

// Returns the disk with this serial number, or 0.
static DEVINST find_disk(const wchar_t* serial) {
    wchar_t* list = list_disks();

    for (wchar_t* id = list; id && *id; id += wcslen(id) + 1) {
        wchar_t upper[512];
        DEVINST disk;

        wcsncpy(upper, id, 511);

        upper[511] = 0;

        _wcsupr(upper);

        if (!wcsstr(upper, serial) || CM_Locate_DevNodeW(&disk, id, CM_LOCATE_DEVNODE_NORMAL) != CR_SUCCESS)
            continue;

        printf("disk %ls\n", id);

        return disk;
    }

    return 0;
}

// Returns the nearest ancestor that is removable, which for USB storage is the USB device.
static DEVINST find_removable(DEVINST device) {
    for (int depth = 0; depth < 8; depth++) {
        ULONG status, problem;
        DEVINST parent;

        if (CM_Get_DevNode_Status(&status, &problem, device, 0) == CR_SUCCESS && (status & DN_REMOVABLE))
            break;

        if (CM_Get_Parent(&parent, device, 0) != CR_SUCCESS)
            break;

        device = parent;
    }

    return device;
}

static HANDLE open_volume(wchar_t* id) {
    wchar_t path[1024] = L"";
    HANDLE h;

    if (CM_Get_Device_Interface_ListW(&volume_guid, id, path, 1024, CM_GET_DEVICE_INTERFACE_LIST_PRESENT) !=
            CR_SUCCESS ||
        !path[0])
        return INVALID_HANDLE_VALUE;

    h = CreateFileW(path, FILE_READ_ATTRIBUTES, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        printf("holders: can't open %ls: %lu\n", path, GetLastError());

    return h;
}

static void print_process(DWORD id) {
    HANDLE process = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, FALSE, id);
    wchar_t image[MAX_PATH] = L"?";
    DWORD length = MAX_PATH;

    if (process) {
        QueryFullProcessImageNameW(process, 0, image, &length);
        CloseHandle(process);
    }

    printf(" %lu=%ls", id, image);
}

// Prints the processes that have files open on the volume with this device instance ID.
static void print_holders(wchar_t* id) {
    static process_ids processes;
    HANDLE h = open_volume(id);
    IO_STATUS_BLOCK iosb;
    NTSTATUS status;

    if (h == INVALID_HANDLE_VALUE)
        return;

    status = NtQueryInformationFile(h, &iosb, &processes, sizeof(processes),
                                    (FILE_INFORMATION_CLASS)PROCESS_IDS_USING_FILE);

    printf("holders (%08lx):", (ULONG)status);

    for (ULONG i = 0; NT_SUCCESS(status) && i < processes.count && i < ARRAYSIZE(processes.ids); i++)
        print_process((DWORD)processes.ids[i]);

    printf("\n");
    CloseHandle(h);
}

static const wchar_t* get_veto_name(PNP_VETO_TYPE veto) {
    static const wchar_t* const names[] = {
        L"Unknown", L"LegacyDevice", L"PendingClose", L"WindowsApp", L"WindowsService", L"OutstandingOpen", L"Device",
        L"Driver", L"IllegalDeviceRequest", L"InsufficientPower", L"NonDisableable", L"LegacyDriver",
        L"InsufficientRights", L"AlreadyRemoved",
    };

    return (unsigned)veto < ARRAYSIZE(names) ? names[veto] : L"?";
}

static int eject(DEVINST device) {
    PNP_VETO_TYPE veto = PNP_VetoTypeUnknown;
    wchar_t id[512], vetoer[MAX_PATH] = L"";
    CONFIGRET result;

    if (CM_Get_Device_IDW(device, id, 512, 0) == CR_SUCCESS)
        printf("ejecting %ls\n", id);

    result = CM_Request_Device_EjectW(device, &veto, vetoer, MAX_PATH, 0);

    if (result == CR_SUCCESS && veto == PNP_VetoTypeUnknown) {
        printf("EJECT_OK\n");

        return 0;
    }

    if (veto != PNP_VetoTypeUnknown || result == CR_REMOVE_VETOED) {
        printf("EJECT_VETOED %ls %ls\n", get_veto_name(veto), vetoer[0] ? vetoer : L"-");
        print_holders(vetoer);

        return 1;
    }

    printf("EJECT_FAILED %lu\n", result);

    return 2;
}

int wmain(int argc, wchar_t** argv) {
    DEVINST disk;

    setvbuf(stdout, NULL, _IONBF, 0);

    if (argc != 2) {
        printf("usage: ejector <disk serial>\n");

        return 64;
    }

    disk = find_disk(argv[1]);

    if (!disk) {
        printf("EJECT_FAILED no disk with serial %ls\n", argv[1]);

        return 2;
    }

    return eject(find_removable(disk));
}
