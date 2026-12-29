// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// A filter driver which is only for the test VM (test F20). When started, it attaches itself to the
// disk specified by the value "Device" in its service key. It can then make the disk ask for its
// medium to be verified, as Windows' disk driver does if a request to a removable disk times out
// (event 153 with SRB_STATUS_TIMEOUT).
//
//     opening \\.\wlverify\same    sets the disk driver's flag for this. Until somebody clears it, requests fail with
//                                  STATUS_VERIFY_REQUIRED unless they override it. The next two flushes also fail like this.
//     opening \\.\wlverify\other   makes all further requests fail like this, and reads that override it return zeroes, as if
//                                  there were a different medium in the drive. No more writes reach the disk, as after a power
//                                  cut.

#include <ntddk.h>
#include <stdbool.h>

typedef struct {
    PDEVICE_OBJECT lower; // NULL for the control device
    PDEVICE_OBJECT disk;
} extension;

typedef union {
    KEY_VALUE_PARTIAL_INFORMATION info;
    UCHAR bytes[512];
} registry_value;

NTSTATUS NTAPI DriverEntry(PDRIVER_OBJECT driver, PUNICODE_STRING service_key);

static UNICODE_STRING control_name = RTL_CONSTANT_STRING(L"\\Device\\wlverify");
static UNICODE_STRING control_link = RTL_CONSTANT_STRING(L"\\DosDevices\\wlverify");
static PDEVICE_OBJECT control_device;
static PDEVICE_OBJECT filter;
static volatile LONG flushes_to_refuse;
static volatile LONG other_medium;

static NTSTATUS complete(PIRP irp, NTSTATUS status, ULONG_PTR information) {
    irp->IoStatus.Status = status;
    irp->IoStatus.Information = information;

    IoCompleteRequest(irp, IO_NO_INCREMENT);

    return status;
}

static NTSTATUS follow_command(PUNICODE_STRING name) {
    UNICODE_STRING same = RTL_CONSTANT_STRING(L"\\same");
    UNICODE_STRING other = RTL_CONSTANT_STRING(L"\\other");
    PDEVICE_OBJECT device = filter;

    if (device && RtlEqualUnicodeString(name, &same, TRUE)) {
        ((extension*)device->DeviceExtension)->disk->Flags |= DO_VERIFY_VOLUME;

        InterlockedExchange(&flushes_to_refuse, 2);

        return STATUS_SUCCESS;
    }

    if (device && RtlEqualUnicodeString(name, &other, TRUE)) {
        InterlockedExchange(&other_medium, 1);

        return STATUS_SUCCESS;
    }

    return STATUS_OBJECT_NAME_NOT_FOUND;
}

static NTSTATUS dispatch_control(PIRP irp, PIO_STACK_LOCATION location) {
    switch (location->MajorFunction) {
        case IRP_MJ_CREATE:
            return complete(irp, follow_command(&location->FileObject->FileName), 0);
        case IRP_MJ_CLEANUP:
        case IRP_MJ_CLOSE:
            return complete(irp, STATUS_SUCCESS, 0);
        case IRP_MJ_WRITE:
            return complete(irp, STATUS_SUCCESS, location->Parameters.Write.Length);
        default:
            return complete(irp, STATUS_INVALID_DEVICE_REQUEST, 0);
    }
}

static NTSTATUS read_zeros(PIRP irp, ULONG size) {
    void* data = MmGetSystemAddressForMdlSafe(irp->MdlAddress, HighPagePriority);

    if (!data)
        return complete(irp, STATUS_INSUFFICIENT_RESOURCES, 0);

    RtlZeroMemory(data, size);

    return complete(irp, STATUS_SUCCESS, size);
}

static bool wants_verification(UCHAR major) {
    if (other_medium)
        return true;

    return major == IRP_MJ_FLUSH_BUFFERS && flushes_to_refuse > 0 && InterlockedDecrement(&flushes_to_refuse) >= 0;
}

// Completes a read, write or flush if the disk isn't supposed to see it. Returns whether it did.
static bool answer(PDEVICE_OBJECT disk, PIRP irp, PIO_STACK_LOCATION location, NTSTATUS* status) {
    UCHAR major = location->MajorFunction;
    bool overrides = major != IRP_MJ_FLUSH_BUFFERS && (location->Flags & SL_OVERRIDE_VERIFY_VOLUME);

    if (other_medium && major == IRP_MJ_READ && overrides && irp->MdlAddress) {
        *status = read_zeros(irp, location->Parameters.Read.Length);

        return true;
    }

    // pretend that it was written to the other medium
    if (other_medium && major == IRP_MJ_WRITE && overrides) {
        *status = complete(irp, STATUS_SUCCESS, location->Parameters.Write.Length);

        return true;
    }

    if (overrides || !wants_verification(major))
        return false;

    if (irp->Tail.Overlay.Thread)
        IoSetHardErrorOrVerifyDevice(irp, disk);

    *status = complete(irp, STATUS_VERIFY_REQUIRED, 0);

    return true;
}

static NTSTATUS remove_filter(PDEVICE_OBJECT device, PIRP irp) {
    PDEVICE_OBJECT lower = ((extension*)device->DeviceExtension)->lower;
    NTSTATUS status;

    IoSkipCurrentIrpStackLocation(irp);

    status = IoCallDriver(lower, irp);

    if (filter == device)
        filter = NULL;

    IoDetachDevice(lower);
    IoDeleteDevice(device);

    return status;
}

static NTSTATUS NTAPI dispatch(PDEVICE_OBJECT device, PIRP irp) {
    PIO_STACK_LOCATION location = IoGetCurrentIrpStackLocation(irp);
    extension* ext = device->DeviceExtension;
    UCHAR major = location->MajorFunction;
    NTSTATUS status;

    if (device == control_device)
        return dispatch_control(irp, location);

    if ((major == IRP_MJ_READ || major == IRP_MJ_WRITE || major == IRP_MJ_FLUSH_BUFFERS) &&
        answer(ext->disk, irp, location, &status))
        return status;

    if (major == IRP_MJ_PNP && location->MinorFunction == IRP_MN_REMOVE_DEVICE)
        return remove_filter(device, irp);

    if (major != IRP_MJ_POWER) {
        IoSkipCurrentIrpStackLocation(irp);

        return IoCallDriver(ext->lower, irp);
    }

    PoStartNextPowerIrp(irp);
    IoSkipCurrentIrpStackLocation(irp);

    return PoCallDriver(ext->lower, irp);
}

static void detach_filter(void) {
    LARGE_INTEGER second = { .QuadPart = -10000 * 1000 };
    PDEVICE_OBJECT device = filter;

    if (!device)
        return;

    filter = NULL;

    IoDetachDevice(((extension*)device->DeviceExtension)->lower);

    // wait for requests that are still going through us
    KeDelayExecutionThread(KernelMode, FALSE, &second);
    IoDeleteDevice(device);
}

static void NTAPI unload(PDRIVER_OBJECT driver) {
    UNREFERENCED_PARAMETER(driver);

    detach_filter();
    IoDeleteSymbolicLink(&control_link);
    IoDeleteDevice(control_device);
}

static NTSTATUS read_disk_name(PUNICODE_STRING service_key, registry_value* value, UNICODE_STRING* disk) {
    UNICODE_STRING name = RTL_CONSTANT_STRING(L"Device");
    OBJECT_ATTRIBUTES attributes;
    NTSTATUS status;
    HANDLE key;
    ULONG size;

    InitializeObjectAttributes(&attributes, service_key, OBJ_KERNEL_HANDLE | OBJ_CASE_INSENSITIVE, NULL, NULL);

    status = ZwOpenKey(&key, KEY_QUERY_VALUE, &attributes);

    if (!NT_SUCCESS(status))
        return status;

    status = ZwQueryValueKey(key, &name, KeyValuePartialInformation, value, sizeof(*value), &size);

    ZwClose(key);

    if (!NT_SUCCESS(status))
        return status;

    disk->Buffer = (PWCH)value->info.Data;
    disk->Length = disk->MaximumLength = (USHORT)(value->info.DataLength - sizeof(WCHAR));

    return STATUS_SUCCESS;
}

static NTSTATUS create_control(PDRIVER_OBJECT driver) {
    NTSTATUS status = IoCreateDevice(driver, sizeof(extension), &control_name, FILE_DEVICE_UNKNOWN, 0, FALSE,
                                     &control_device);

    if (!NT_SUCCESS(status))
        return status;

    ((extension*)control_device->DeviceExtension)->lower = NULL;

    status = IoCreateSymbolicLink(&control_link, &control_name);

    if (!NT_SUCCESS(status))
        IoDeleteDevice(control_device);

    return status;
}

static NTSTATUS attach_to(PDRIVER_OBJECT driver, PDEVICE_OBJECT disk, PDEVICE_OBJECT top) {
    PDEVICE_OBJECT device;
    extension* ext;
    NTSTATUS status = IoCreateDevice(driver, sizeof(extension), NULL, top->DeviceType, top->Characteristics, FALSE,
                                     &device);

    if (!NT_SUCCESS(status))
        return status;

    ext = device->DeviceExtension;
    ext->disk = disk;
    device->Flags |= top->Flags & (DO_DIRECT_IO | DO_BUFFERED_IO | DO_POWER_PAGABLE | DO_POWER_INRUSH);

    status = IoAttachDeviceToDeviceStackSafe(device, disk, &ext->lower);

    if (!NT_SUCCESS(status)) {
        IoDeleteDevice(device);

        return status;
    }

    filter = device;
    device->Flags &= ~DO_DEVICE_INITIALIZING;

    return STATUS_SUCCESS;
}

static NTSTATUS create_filter(PDRIVER_OBJECT driver, PUNICODE_STRING disk) {
    PDEVICE_OBJECT top;
    PFILE_OBJECT file;
    NTSTATUS status = IoGetDeviceObjectPointer(disk, FILE_READ_ATTRIBUTES, &file, &top);

    if (!NT_SUCCESS(status))
        return status;

    status = attach_to(driver, file->DeviceObject, top);

    ObDereferenceObject(file);

    return status;
}

NTSTATUS NTAPI DriverEntry(PDRIVER_OBJECT driver, PUNICODE_STRING service_key) {
    registry_value value;
    UNICODE_STRING disk;
    NTSTATUS status = read_disk_name(service_key, &value, &disk);

    if (!NT_SUCCESS(status))
        return status;

    for (int i = 0; i <= IRP_MJ_MAXIMUM_FUNCTION; i++)
        driver->MajorFunction[i] = dispatch;

    driver->DriverUnload = unload;

    status = create_control(driver);

    if (!NT_SUCCESS(status))
        return status;

    status = create_filter(driver, &disk);

    if (!NT_SUCCESS(status)) {
        IoDeleteSymbolicLink(&control_link);
        IoDeleteDevice(control_device);
    }

    return status;
}
