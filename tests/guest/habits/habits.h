// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#pragma once

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winioctl.h>
#include <winternl.h>
#include <sddl.h>
#include <aclapi.h>
#include <stdarg.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define SECOND 10000000LL
#define MB (1u << 20)
#define SHARE_ALL (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)

// missing from some versions of the MinGW headers
#define INFO_DISPOSITION_EX 21
#define INFO_RENAME_EX 22
#define DISPOSE_DELETE 0x01
#define DISPOSE_POSIX 0x02
#define DISPOSE_IGNORE_READONLY 0x10
#define RENAME_REPLACE 0x01
#define RENAME_POSIX 0x02
#define NT_RENAME 10
#define NT_LINK 11
#define NT_HARD_LINKS 46
#define NT_DISPOSITION_EX 64
#define NT_STAT 68
#define STATUS_FILE_DELETED ((NTSTATUS)0xC0000123)
#define STATUS_MORE_NAMES ((NTSTATUS)0x80000005) // STATUS_BUFFER_OVERFLOW

typedef struct {
    DWORD Flags;
    HANDLE RootDirectory;
    DWORD FileNameLength;
    WCHAR FileName[MAX_PATH];
} rename_request;

extern const wchar_t* dir; // directory for the files of the checks
extern const char* check_name;
extern bool failed; // the current check has reported something

// common.c
void report(const char* fmt, ...);
const wchar_t* get_path(const wchar_t* name);
HANDLE open_file(const wchar_t* name, DWORD access, DWORD share, DWORD disposition, DWORD flags);
void write_at(HANDLE h, uint64_t off, const void* data, DWORD len);
bool has_at(HANDLE h, uint64_t off, const void* data, DWORD len);
void make_file(const wchar_t* name, const char* text);
bool has_content(const wchar_t* name, const char* text);
LONGLONG get_time(void);
LONGLONG get_write_time(HANDLE h);
LONGLONG get_write_time_of(const wchar_t* name);
bool rename_to(HANDLE h, const wchar_t* name, DWORD flags);
HANDLE create_allocated(const wchar_t* name, LONGLONG space, ULONG disposition); // there's no Win32 function for this
bool zero_range(HANDLE h, uint64_t from, uint64_t to);
void fill_pages(HANDLE h, unsigned pages, char c);
void check_pages(HANDLE h, unsigned from, unsigned to, char c, const char* what);
NTSTATUS set_name(HANDLE h, ULONG class, const wchar_t* name, bool replace);
void set_size(HANDLE h, LONGLONG size);

// the checks
void check_time_of_a_write(void);
void check_time_after_the_cache(void);
void check_time_given_by_another_handle(void);
void check_time_given_while_open(void);
void check_time_of_a_long_open_file(void);
void check_times_by_the_clock(void);
void check_time_after_a_stream(void);
void check_replace_an_open_file(void);
void check_delete_read_only(void);
void check_overwrite_hidden(void);
void check_attributes_of_others(void);
void check_attributes_kept(void);
void check_attributes_from_the_start(void);
void check_names_with_a_dot(void);
void check_sizes_told(void);
void check_sparse_flag(void);
void check_emptied_while_open(void);
void check_emptied_against_the_sharing(void);
void check_new_file_named_as_a_deleted_one(void);
void check_new_file_named_as_a_folder(void);
void check_stream_of_a_file_that_goes(void);
void check_list_of_names(void);
void check_volume_for_oneself(void);
void check_volume_locked_by_one(void);
void check_deletion_taken_back(void);
void check_deleted_file(void);
void check_deleted_by_both_names(void);
void check_one_name_deleted(void);
void check_only_name_deleted(void);
void check_replaced_before_deleted(void);
void check_link_over_its_own_name(void);
void check_zero_a_long_range(void);
void check_zero_a_mapped_range(void);
void check_ranges_of_a_sparse_file(void);
void check_zero_past_the_end(void);
void check_zero_a_locked_range(void);
void check_unbuffered_write_to_a_mapped_file(void);
void check_sharing_with_who_has_it_mapped(void);
void check_copy_of_a_file_being_written(void);
void check_clone_of_a_locked_range(void);
void check_space_allocated(void);
void check_space_told(void);
void check_cut_after_growing(void);
void check_allocating_less(void);
void check_space_allocated_for_a_stream(void);
void check_size_of_a_folder(void);
void check_streams_of_a_file(void);
void check_stream_names(void);
void check_stream_deleted_and_made_again(void);
void check_read_only_from_the_start(void);
void check_stream_of_a_folder(void);
void check_names_with_colons(void);
void check_streams_by_a_handle(void);
void check_file_of_a_stream(void);
void check_streams_of_an_emptied_file(void);
void check_sharing_of_streams(void);
void check_copy_with_a_large_stream(void);
void check_streams_renamed(void);
void check_data_made_a_stream(void);
void check_file_renamed_with_an_open_stream(void);
void check_mapped_stream(void);
void check_acl_of_a_new_file(void);
void check_replace_without_the_right(void);
void check_rights_from_elsewhere(void);
void check_emptied_without_the_right(void);
void check_restored_from_a_backup(void);
void check_effective_access(void);
void check_wrong_descriptors(void);
void check_volume_of_a_folder(void);
void check_renamed_through_another_handle(void);
void check_folder_into_itself(void);
void check_forbidden_characters(void);
void check_names_of_links(void);
void check_length_of_a_name(void);
void check_length_of_a_streams_name(void);
void check_ids_after_a_move(void);
void check_ids_in_a_listing(void);
void check_ids_of_8_bytes(void);
void check_paths_by_id(void);
void check_junctions(void);
void check_mklink(void);
void check_own_reparse_points(void);
void check_wrong_reparse_requests(void);
void check_object_ids(void);
void check_rename_around_an_open_file(void);
void check_links_to_folders(void);
void check_links_elsewhere(void);
void check_listing_in_small_buffers(void);
void check_links_of_others(void);
void check_not_a_reparse_point(void);
void check_short_symlink(void);
void check_reparse_through_a_stream(void);
void check_new_file_through_a_link(void);
void check_write_to_a_deleted_link(void);
void check_who_may_write_data(void);
void check_callers_eas(void);
void check_large_eas(void);
void check_oplock_after_oplock(void);
void check_killed_while_waiting(void);
void check_open_cancelled_while_waiting(void);
void check_wild_pointers(void);
void check_wild_pointers_that_wait(void);
void check_size_after_a_failed_write(void);
