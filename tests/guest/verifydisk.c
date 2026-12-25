/* SPDX-License-Identifier: LGPL-2.1-or-later
 * Copyright (C) 2026 Dénes Tornyi */

/* A filter driver for the test VM only (test F20). Started, it attaches itself to the disk
 * its service key's "Device" value names. Told to, it has the disk want its medium verified,
 * as Windows' disk driver does when a removable disk lets a request time out (seen with event
 * 153 and SRB_STATUS_TIMEOUT).
 *
 *   writing to \\.\wlverify\same    the disk driver's flag for it is set (until somebody clears it,
 *                                it answers requests that don't override it with
 *                                STATUS_VERIFY_REQUIRED), and the next two flushes get that too
 *   writing to \\.\wlverify\other   all requests get it from now on, and reads that override it
 *                                find zeros: another medium is in the drive (no write gets to
 *                                the disk any more: as after a power cut) */

#include <ntddk.h>
#include <stdbool.h>

NTSTATUS NTAPI DriverEntry(PDRIVER_OBJECT drvobj, PUNICODE_STRING regpath);

typedef struct {
    PDEVICE_OBJECT lower;       // NULL: the control device
    PDEVICE_OBJECT disk;
} extension;

static PDEVICE_OBJECT ctl, filter;
static volatile LONG armed, other_medium;

static NTSTATUS complete(PIRP Irp, NTSTATUS Status, ULONG_PTR info) {
    Irp->IoStatus.Status = Status;
    Irp->IoStatus.Information = info;

    IoCompleteRequest(Irp, IO_NO_INCREMENT);

    return Status;
}

static NTSTATUS control(PIRP Irp, PIO_STACK_LOCATION sl) {
    UNICODE_STRING same = RTL_CONSTANT_STRING(L"\\same"), other = RTL_CONSTANT_STRING(L"\\other");

    switch (sl->MajorFunction) {
        case IRP_MJ_CREATE:
            if (filter && RtlEqualUnicodeString(&sl->FileObject->FileName, &same, TRUE)) {
                PDEVICE_OBJECT dev = filter;

                if (dev)
                    ((extension*)dev->DeviceExtension)->disk->Flags |= DO_VERIFY_VOLUME;

                InterlockedExchange(&armed, 2);
            } else if (filter && RtlEqualUnicodeString(&sl->FileObject->FileName, &other, TRUE))
                InterlockedExchange(&other_medium, 1);
            else
                return complete(Irp, STATUS_OBJECT_NAME_NOT_FOUND, 0);

            return complete(Irp, STATUS_SUCCESS, 0);
        case IRP_MJ_CLEANUP:
        case IRP_MJ_CLOSE:
            return complete(Irp, STATUS_SUCCESS, 0);
        case IRP_MJ_WRITE:
            return complete(Irp, STATUS_SUCCESS, sl->Parameters.Write.Length);
        default:
            return complete(Irp, STATUS_INVALID_DEVICE_REQUEST, 0);
    }
}

static NTSTATUS NTAPI dispatch(PDEVICE_OBJECT DeviceObject, PIRP Irp) {
    PIO_STACK_LOCATION sl = IoGetCurrentIrpStackLocation(Irp);
    extension* ext = DeviceObject->DeviceExtension;
    PDEVICE_OBJECT lower = ext->lower;
    UCHAR major = sl->MajorFunction;
    NTSTATUS Status;

    if (DeviceObject == ctl)
        return control(Irp, sl);

    if (major == IRP_MJ_READ || major == IRP_MJ_WRITE || major == IRP_MJ_FLUSH_BUFFERS) {
        bool overrides = major != IRP_MJ_FLUSH_BUFFERS && (sl->Flags & SL_OVERRIDE_VERIFY_VOLUME);

        if (other_medium && major == IRP_MJ_READ && overrides && Irp->MdlAddress) {
            void* p = MmGetSystemAddressForMdlSafe(Irp->MdlAddress, HighPagePriority);

            if (p)
                RtlZeroMemory(p, sl->Parameters.Read.Length);

            return complete(Irp, p ? STATUS_SUCCESS : STATUS_INSUFFICIENT_RESOURCES,
                            p ? sl->Parameters.Read.Length : 0);
        }

        if (other_medium && major == IRP_MJ_WRITE && overrides)
            return complete(Irp, STATUS_SUCCESS, sl->Parameters.Write.Length);   // written to the other medium

        if (!overrides &&
            (other_medium || (major == IRP_MJ_FLUSH_BUFFERS && armed > 0 && InterlockedDecrement(&armed) >= 0))) {
            if (Irp->Tail.Overlay.Thread)
                IoSetHardErrorOrVerifyDevice(Irp, ext->disk);

            return complete(Irp, STATUS_VERIFY_REQUIRED, 0);
        }
    }

    if (major == IRP_MJ_POWER)
        PoStartNextPowerIrp(Irp);

    IoSkipCurrentIrpStackLocation(Irp);

    if (major == IRP_MJ_POWER)
        return PoCallDriver(lower, Irp);

    if (major != IRP_MJ_PNP || sl->MinorFunction != IRP_MN_REMOVE_DEVICE)
        return IoCallDriver(lower, Irp);

    Status = IoCallDriver(lower, Irp);

    if (filter == DeviceObject)
        filter = NULL;

    IoDetachDevice(lower);
    IoDeleteDevice(DeviceObject);

    return Status;
}

static void NTAPI unload(PDRIVER_OBJECT drvobj) {
    UNICODE_STRING link = RTL_CONSTANT_STRING(L"\\DosDevices\\wlverify");
    PDEVICE_OBJECT dev = filter;
    LARGE_INTEGER t;

    UNREFERENCED_PARAMETER(drvobj);

    if (dev) {
        filter = NULL;

        IoDetachDevice(((extension*)dev->DeviceExtension)->lower);

        t.QuadPart = -10000 * 1000;     // requests on their way through

        KeDelayExecutionThread(KernelMode, FALSE, &t);
        IoDeleteDevice(dev);
    }

    IoDeleteSymbolicLink(&link);
    IoDeleteDevice(ctl);
}

NTSTATUS NTAPI DriverEntry(PDRIVER_OBJECT drvobj, PUNICODE_STRING regpath) {
    union {
        KEY_VALUE_PARTIAL_INFORMATION info;
        UCHAR buf[512];
    } u;

    UNICODE_STRING name = RTL_CONSTANT_STRING(L"Device"), link = RTL_CONSTANT_STRING(L"\\DosDevices\\wlverify"),
                   ctl_name = RTL_CONSTANT_STRING(L"\\Device\\wlverify");

    PDEVICE_OBJECT dev = NULL, top;
    OBJECT_ATTRIBUTES oa;
    PFILE_OBJECT fo;
    extension* ext;
    NTSTATUS Status;
    HANDLE key;
    ULONG len;

    InitializeObjectAttributes(&oa, regpath, OBJ_KERNEL_HANDLE | OBJ_CASE_INSENSITIVE, NULL, NULL);

    Status = ZwOpenKey(&key, KEY_QUERY_VALUE, &oa);

    if (!NT_SUCCESS(Status))
        return Status;

    Status = ZwQueryValueKey(key, &name, KeyValuePartialInformation, &u, sizeof(u), &len);

    ZwClose(key);

    if (!NT_SUCCESS(Status))
        return Status;

    for (int i = 0; i <= IRP_MJ_MAXIMUM_FUNCTION; i++)
        drvobj->MajorFunction[i] = dispatch;

    drvobj->DriverUnload = unload;

    Status = IoCreateDevice(drvobj, sizeof(extension), &ctl_name, FILE_DEVICE_UNKNOWN, 0, FALSE, &ctl);

    if (!NT_SUCCESS(Status))
        return Status;

    ((extension*)ctl->DeviceExtension)->lower = NULL;
    Status = IoCreateSymbolicLink(&link, &ctl_name);

    if (!NT_SUCCESS(Status))
        goto fail;

    name.Buffer = (PWCH)u.info.Data;
    name.Length = name.MaximumLength = (USHORT)(u.info.DataLength - sizeof(WCHAR));
    Status = IoGetDeviceObjectPointer(&name, FILE_READ_ATTRIBUTES, &fo, &top);

    if (!NT_SUCCESS(Status))
        goto fail_link;

    Status = IoCreateDevice(drvobj, sizeof(extension), NULL, top->DeviceType, top->Characteristics, FALSE, &dev);

    if (NT_SUCCESS(Status)) {
        ext = dev->DeviceExtension;
        ext->disk = fo->DeviceObject;
        dev->Flags |= top->Flags & (DO_DIRECT_IO | DO_BUFFERED_IO | DO_POWER_PAGABLE | DO_POWER_INRUSH);
        Status = IoAttachDeviceToDeviceStackSafe(dev, fo->DeviceObject, &ext->lower);
    }

    ObDereferenceObject(fo);

    if (!NT_SUCCESS(Status)) {
        if (dev)
            IoDeleteDevice(dev);

        goto fail_link;
    }

    filter = dev;
    dev->Flags &= ~DO_DEVICE_INITIALIZING;

    return STATUS_SUCCESS;

fail_link:
    IoDeleteSymbolicLink(&link);

fail:
    IoDeleteDevice(ctl);

    return Status;
}
