// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#define WIN32_NO_STATUS
#include <windows.h>
#undef WIN32_NO_STATUS
#include <winioctl.h>
#include <winternl.h>
#include <ntstatus.h>
#include <sddl.h>
#include <stdint.h>
#include <stdbool.h>
#include <stdarg.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <wchar.h>
#include "../../../btrfs/src/btrfsioctl.h"

#define SECTOR 4096
#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

// BTRFS_INODE_*
#define INODE_NODATACOW 0x2
#define INODE_NOCOMPRESS 0x8
#define INODE_NODUMP 0x80
#define INODE_COMPRESS 0x800

#ifndef FSCTL_DUPLICATE_EXTENTS_TO_FILE
#define FSCTL_DUPLICATE_EXTENTS_TO_FILE CTL_CODE(FILE_DEVICE_FILE_SYSTEM, 209, METHOD_BUFFERED, FILE_WRITE_DATA)
#endif

NTSTATUS NTAPI NtSetEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG);
NTSTATUS NTAPI NtFlushBuffersFile(HANDLE, PIO_STATUS_BLOCK);
NTSTATUS NTAPI NtFsControlFile(HANDLE, HANDLE, PIO_APC_ROUTINE, PVOID, PIO_STATUS_BLOCK, ULONG, PVOID, ULONG, PVOID,
                               ULONG);

// common.c
void die(const char* what);
void check(NTSTATUS status, const char* what);
void expect(bool right, const char* what, NTSTATUS status);
extern int faults; // number of failures found by expect
NTSTATUS ctl(HANDLE h, ULONG code, void* in, ULONG inlen, void* out, ULONG outlen);
void enable_manage_volume(void);
HANDLE open_path(const wchar_t* path, DWORD access, DWORD disposition);
HANDLE open_root(const wchar_t* letter);
HANDLE open_volume(const wchar_t* letter);
void commit(const wchar_t* letter);
void dismount(const wchar_t* letter);
LONG nonpaged_pieces(void);
LONG paged_pieces(void);

// files.c
void read_inode_info(HANDLE h, btrfs_inode_info* info);
void write_inode_info(HANDLE h, btrfs_set_inode_info* info);
NTSTATUS clone_range(HANDLE from, uint64_t from_offset, HANDLE to, uint64_t to_offset, uint64_t length);
void posix_delete(const wchar_t* path);
void put_text(const wchar_t* path, const char* text);
bool text_is(const wchar_t* path, const char* text);
NTSTATUS rename_over(const wchar_t* path, const wchar_t* to, bool replace);
NTSTATUS rename_by_handle(const wchar_t* path, const wchar_t* to);
NTSTATUS set_xattr(HANDLE h, const char* name, const void* value, USHORT len);

// subvolumes.c
void make_subvolume(const wchar_t* dir, const wchar_t* name);
NTSTATUS snapshot_by_handle(HANDLE dir, HANDLE subvol, const wchar_t* name);

// deleted.c
NTSTATUS send_by_handle(HANDLE subvol, HANDLE parent, HANDLE clone);

// balance.c
NTSTATUS wait_balance(HANDLE h, bool stop);
void balance(const wchar_t* letter, const wchar_t* profile);

// contents.c
void fill_blocks(uint8_t* p, uint32_t n, uint64_t seed, bool random);
uint64_t draw(uint64_t* state);
uint32_t draw_below(uint64_t* state, uint32_t n);
void draw_bytes(uint64_t* state, uint8_t* p, uint32_t n);
bool read_at(HANDLE h, uint64_t offset, uint8_t* p, uint32_t n, DWORD* got);
bool write_at(HANDLE h, uint64_t offset, const uint8_t* p, uint32_t n);

// The commands, which are described in main.c. argv[0] is the first argument of the command.
int run_subvol(int argc, wchar_t** argv);
int run_snapshot(int argc, wchar_t** argv);
int run_newsnap(int argc, wchar_t** argv);
int run_compress(int argc, wchar_t** argv);
int run_nocow(int argc, wchar_t** argv);
int run_info(int argc, wchar_t** argv);
int run_reflink(int argc, wchar_t** argv);
int run_clonetail(int argc, wchar_t** argv);
int run_scrub(int argc, wchar_t** argv);
int run_balance(int argc, wchar_t** argv);
int run_balusage(int argc, wchar_t** argv);
int run_devices(int argc, wchar_t** argv);
int run_adddev(int argc, wchar_t** argv);
int run_rmdev(int argc, wchar_t** argv);
int run_busy(int argc, wchar_t** argv);
int run_resize(int argc, wchar_t** argv);
int run_flush(int argc, wchar_t** argv);
int run_fill(int argc, wchar_t** argv);
int run_stress(int argc, wchar_t** argv);
int run_fragcomp(int argc, wchar_t** argv);
int run_symwrite(int argc, wchar_t** argv);
int run_reread(int argc, wchar_t** argv);
int run_overlapped(int argc, wchar_t** argv);
int run_unreadable(int argc, wchar_t** argv);
int run_overwriting(int argc, wchar_t** argv);
int run_snapcommit(int argc, wchar_t** argv);
int run_rpointers(int argc, wchar_t** argv);
int run_fullstress(int argc, wchar_t** argv);
int run_inode(int argc, wchar_t** argv);
int run_stream(int argc, wchar_t** argv);
int run_mknod(int argc, wchar_t** argv);
int run_byid(int argc, wchar_t** argv);
int run_mknods(int argc, wchar_t** argv);
int run_snapvolume(int argc, wchar_t** argv);
int run_oldhandles(int argc, wchar_t** argv);
int run_oldmount(int argc, wchar_t** argv);
int run_usage(int argc, wchar_t** argv);
int run_aclagain(int argc, wchar_t** argv);
int run_streams(int argc, wchar_t** argv);
int run_streamsagain(int argc, wchar_t** argv);
int run_send(int argc, wchar_t** argv);
int run_sendcancel(int argc, wchar_t** argv);
int run_senddismount(int argc, wchar_t** argv);
int run_sendbusy(int argc, wchar_t** argv);
int run_sendclose(int argc, wchar_t** argv);
int run_delsubvol(int argc, wchar_t** argv);
int run_samehash(int argc, wchar_t** argv);
int run_samenames(int argc, wchar_t** argv);
int run_commits(int argc, wchar_t** argv);
int run_nearfull(int argc, wchar_t** argv);
int run_changing(int argc, wchar_t** argv);
int run_unaligned(int argc, wchar_t** argv);
int run_crowd(int argc, wchar_t** argv);
int run_longpath(int argc, wchar_t** argv);
int run_sendlong(int argc, wchar_t** argv);
int run_readers(int argc, wchar_t** argv);
