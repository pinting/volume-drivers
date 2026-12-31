// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Small checks for things that programs assume about a filesystem, for test F37. For example, who
// can read a new file, when the times of a file change, what can be replaced, and what a zeroed
// range contains.
//
//     habits <directory> [acl] [streams] [sparse] [posix] [clock] [linknames] [cancel] [objectid] [dataname]
//         [@text ...]
//         The words are the features supported by the filesystem. With @text this only runs the checks whose names contain
//         the text.
//
// Prints "OK <check>" or "BAD <check>: <why>" for each check, and HABITS_DONE at the end.

#include "habits.h"

typedef struct {
    const char* name;
    const wchar_t* needs; // features that the filesystem has to support
    void (*run)(void);
} check;

static const check checks[] = {
    { "time of a write", L"clock", check_time_of_a_write },
    { "time after the cache", L"clock", check_time_after_the_cache },
    { "time given by another handle", NULL, check_time_given_by_another_handle },
    { "time given while the file is open", L"clock", check_time_given_while_open },
    { "time of a file open for long", L"clock", check_time_of_a_long_open_file },
    { "replacing an open file", L"posix", check_replace_an_open_file },
    { "deleting a read-only file", L"posix", check_delete_read_only },
    { "overwriting and hidden files", NULL, check_overwrite_hidden },
    { "attributes that aren't the caller's", NULL, check_attributes_of_others },
    { "zeroing a long range", L"sparse", check_zero_a_long_range },
    { "zeroing under a mapped view", L"sparse", check_zero_a_mapped_range },
    { "the ranges of a sparse file", L"sparse", check_ranges_of_a_sparse_file },
    { "an oplock right after another", NULL, check_oplock_after_oplock },
    { "a writer killed while it waits", NULL, check_killed_while_waiting },
    { "an open cancelled while it waits", L"cancel", check_open_cancelled_while_waiting },
    { "wild pointers", NULL, check_wild_pointers },
    { "a copy of a file being written", NULL, check_copy_of_a_file_being_written },
    { "a clone of a locked range", NULL, check_clone_of_a_locked_range },
    { "emptying an open file", NULL, check_emptied_while_open },
    { "the volume of a folder", NULL, check_volume_of_a_folder },
    { "the streams of a file", L"streams", check_streams_of_a_file },
    { "stream names", L"streams", check_stream_names },
    { "the ACL of a new file", L"acl", check_acl_of_a_new_file },
    { "replacing without the right", L"acl", check_replace_without_the_right },
    { "rights that aren't the file's", L"acl", check_rights_from_elsewhere },
    { "a file renamed through another handle", NULL, check_renamed_through_another_handle },
    { "removing no reparse point", L"posix", check_not_a_reparse_point },
    { "a symlink that is too short", L"posix", check_short_symlink },
    { "a reparse point through a stream", L"streams", check_reparse_through_a_stream },
    { "zeroing past the end", L"sparse", check_zero_past_the_end },
    { "zeroing a locked range", L"sparse", check_zero_a_locked_range },
    { "a handle to a deleted file", L"posix", check_deleted_file },
    { "a folder moved into itself", NULL, check_folder_into_itself },
    { "characters that can't be in names", NULL, check_forbidden_characters },
    { "the names of links", L"linknames", check_names_of_links },
    { "emptying without the right", L"acl", check_emptied_without_the_right },
    { "large extended attributes", NULL, check_large_eas },
    { "IDs after a move", L"posix", check_ids_after_a_move },
    { "IDs in a listing", L"posix", check_ids_in_a_listing },
    { "IDs of 8 bytes", L"posix", check_ids_of_8_bytes },
    { "paths of files opened by ID", L"streams", check_paths_by_id },
    { "the lists of names of others", L"linknames", check_links_of_others },
    { "the time after a stream was written", L"streams", check_time_after_a_stream },
    { "the caller's list of attributes", L"posix", check_callers_eas },
    { "the length of a name", NULL, check_length_of_a_name },
    { "the length of a stream's name", L"streams", check_length_of_a_streams_name },
    { "space allocated for a file", NULL, check_space_allocated },
    { "the space a file is told to take", NULL, check_space_told },
    { "cut after growing", NULL, check_cut_after_growing },
    { "allocating less than a file has", NULL, check_allocating_less },
    { "space allocated for a stream", L"streams", check_space_allocated_for_a_stream },
    { "a file deleted by both its names", L"posix", check_deleted_by_both_names },
    { "one of two names deleted", L"posix", check_one_name_deleted },
    { "the only name deleted", L"posix", check_only_name_deleted },
    { "a name replaced before it's deleted", L"posix", check_replaced_before_deleted },
    { "a link in place of the file's own name", L"posix", check_link_over_its_own_name },
    { "the size of a folder", NULL, check_size_of_a_folder },
    { "a file that's read-only from the start", L"streams", check_read_only_from_the_start },
    { "a stream of a folder", L"streams", check_stream_of_a_folder },
    { "a stream deleted and made again", L"streams", check_stream_deleted_and_made_again },
    { "wild pointers of requests that wait", NULL, check_wild_pointers_that_wait },
    { "the size after a failed write", NULL, check_size_after_a_failed_write },
    { "times by the clock", L"clock", check_times_by_the_clock },
    { "emptying against the sharing", NULL, check_emptied_against_the_sharing },
    { "a new file named as a deleted one", NULL, check_new_file_named_as_a_deleted_one },
    { "a new file named as a folder", NULL, check_new_file_named_as_a_folder },
    { "a deletion taken back", L"posix", check_deletion_taken_back },
    { "a stream of a file that goes", L"streams", check_stream_of_a_file_that_goes },
    { "a file restored from a backup", L"acl", check_restored_from_a_backup },
    { "a new file through a link", L"posix", check_new_file_through_a_link },
    { "a write to a deleted link", L"posix", check_write_to_a_deleted_link },
    { "requests of who may write data", L"posix", check_who_may_write_data },
    { "the effective access", L"acl", check_effective_access },
    { "wrong security descriptors", L"acl", check_wrong_descriptors },
    { "an unbuffered write to a mapped file", NULL, check_unbuffered_write_to_a_mapped_file },
    { "the list of a file's names", L"linknames", check_list_of_names },
    { "sharing with who has it mapped", NULL, check_sharing_with_who_has_it_mapped },
    { "a volume for oneself", NULL, check_volume_for_oneself },
    { "a volume locked by one", NULL, check_volume_locked_by_one },
    { "the attributes of a file", L"posix", check_attributes_kept },
    { "attributes from the start", L"posix", check_attributes_from_the_start },
    { "names with a dot", L"posix", check_names_with_a_dot },
    { "the sizes a file has", L"posix", check_sizes_told },
    { "a sparse file's flag", L"sparse", check_sparse_flag },
    { "names with colons", L"streams", check_names_with_colons },
    { "streams by a handle", L"streams", check_streams_by_a_handle },
    { "the file of a stream", L"streams", check_file_of_a_stream },
    { "the streams of an emptied file", L"streams", check_streams_of_an_emptied_file },
    { "the sharing of streams", L"streams", check_sharing_of_streams },
    { "streams that are renamed", L"streams", check_streams_renamed },
    { "a copy with a large stream", L"streams", check_copy_with_a_large_stream },
    { "data that becomes a stream", L"dataname", check_data_made_a_stream },
    { "a file renamed with an open stream", L"streams", check_file_renamed_with_an_open_stream },
    { "a mapped stream", L"streams", check_mapped_stream },
    { "junctions", L"posix", check_junctions },
    { "junctions of mklink", L"posix", check_mklink },
    { "reparse points of a program", L"posix", check_own_reparse_points },
    { "wrong reparse requests", L"posix", check_wrong_reparse_requests },
    { "object IDs", L"objectid", check_object_ids },
    { "renaming a folder around an open file", L"posix", check_rename_around_an_open_file },
    { "links to folders", L"posix", check_links_to_folders },
    { "links that lead elsewhere", L"posix", check_links_elsewhere },
    { "a listing in small buffers", NULL, check_listing_in_small_buffers },
};

static bool is_chosen(const check* c, int argc, wchar_t** argv) {
    bool has = !c->needs, chosen = false, choosy = false;
    wchar_t name[64];

    swprintf(name, ARRAYSIZE(name), L"%hs", c->name);

    for (int i = 0; i < argc; i++) {
        if (argv[i][0] == L'@') {
            choosy = true;
            chosen = chosen || wcsstr(name, argv[i] + 1);
        } else if (c->needs && !wcscmp(argv[i], c->needs))
            has = true;
    }

    return has && (chosen || !choosy);
}

int wmain(int argc, wchar_t** argv) {
    setvbuf(stdout, NULL, _IONBF, 0);

    if (argc < 2) {
        printf("usage: see habits/main.c\n");

        return 2;
    }

    dir = argv[1];

    for (size_t i = 0; i < ARRAYSIZE(checks); i++) {
        if (!is_chosen(&checks[i], argc - 2, argv + 2))
            continue;

        check_name = checks[i].name;
        failed = false;

        checks[i].run();

        if (failed)
            printf("\n");
        else
            printf("OK %s\n", check_name);
    }

    printf("HABITS_DONE\n");

    return 0;
}
