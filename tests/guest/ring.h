// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Writes through an I/O ring. There a program can ask for write-through with each write, without having
// opened the file for it. Windows only allows this for files that aren't cached.

#pragma once

#include <windows.h>
#undef NTDDI_VERSION
#define NTDDI_VERSION 0x0A00000C // Windows 11 22H2, the first one with writes in a ring
#include <ioringapi.h>

typedef struct {
    HIORING ring;
    HRESULT(WINAPI* create)(IORING_VERSION, IORING_CREATE_FLAGS, UINT32, UINT32, HIORING*);
    HRESULT(WINAPI* close)(HIORING);
    HRESULT(WINAPI* submit)(HIORING, UINT32, UINT32, UINT32*);
    HRESULT(WINAPI* pop)(HIORING, IORING_CQE*);
    HRESULT(WINAPI* write)(HIORING, IORING_HANDLE_REF, IORING_BUFFER_REF, UINT32, UINT64, FILE_WRITE_FLAGS, UINT_PTR, IORING_SQE_FLAGS);
    HRESULT(WINAPI* flush)(HIORING, IORING_HANDLE_REF, FILE_FLUSH_MODE, UINT_PTR, IORING_SQE_FLAGS);
} io_ring;

// These return whether it worked. If it didn't, the reason is in GetLastError.

static inline BOOL ring_result(HRESULT result) {
    if (SUCCEEDED(result))
        return TRUE;

    SetLastError(HRESULT_FACILITY(result) == FACILITY_WIN32 ? (DWORD)HRESULT_CODE(result) : (DWORD)result);

    return FALSE;
}

static inline BOOL open_ring(io_ring* r) {
    HMODULE dll = GetModuleHandleA("kernelbase.dll");
    IORING_CREATE_FLAGS none = { 0 };

    *(void**)&r->create = (void*)GetProcAddress(dll, "CreateIoRing");
    *(void**)&r->close = (void*)GetProcAddress(dll, "CloseIoRing");
    *(void**)&r->submit = (void*)GetProcAddress(dll, "SubmitIoRing");
    *(void**)&r->pop = (void*)GetProcAddress(dll, "PopIoRingCompletion");
    *(void**)&r->write = (void*)GetProcAddress(dll, "BuildIoRingWriteFile");
    *(void**)&r->flush = (void*)GetProcAddress(dll, "BuildIoRingFlushFile");

    if (!r->create || !r->close || !r->submit || !r->pop || !r->write || !r->flush)
        return FALSE;

    return ring_result(r->create(IORING_VERSION_3, none, 8, 8, &r->ring));
}

// Sends the one request that's in the ring and waits for it.
static inline BOOL ring_finish(io_ring* r) {
    IORING_CQE done;
    HRESULT result = r->submit(r->ring, 1, INFINITE, NULL);

    while (SUCCEEDED(result) && (result = r->pop(r->ring, &done)) == S_FALSE)
        Sleep(0);

    return ring_result(FAILED(result) ? result : done.ResultCode);
}

static inline BOOL ring_write(io_ring* r, HANDLE h, void* data, DWORD size, UINT64 offset, BOOL through) {
    IORING_HANDLE_REF file = { .Kind = IORING_REF_RAW, .Handle.Handle = h };
    IORING_BUFFER_REF from = { .Kind = IORING_REF_RAW, .Buffer.Address = data };

    return ring_result(r->write(r->ring, file, from, size, offset, through ? FILE_WRITE_FLAGS_WRITE_THROUGH : FILE_WRITE_FLAGS_NONE,
                                0, IOSQE_FLAGS_NONE)) && ring_finish(r);
}

static inline BOOL ring_flush(io_ring* r, HANDLE h) {
    IORING_HANDLE_REF file = { .Kind = IORING_REF_RAW, .Handle.Handle = h };

    return ring_result(r->flush(r->ring, file, FILE_FLUSH_DEFAULT, 0, IOSQE_FLAGS_NONE)) && ring_finish(r);
}
