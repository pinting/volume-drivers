// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Files that are replaced, overwritten or deleted.

#include "habits.h"

#define NT_LINKS 46
#define NT_LINK_IDS 62

// A program's open file isn't replaced under it, unless it allowed that (FILE_SHARE_DELETE)
void check_replace_an_open_file(void) {
    HANDLE h, user;

    make_file(L"doc", "the document");
    make_file(L"new", "another");

    user = open_file(L"doc", GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ, OPEN_EXISTING, 0);

    if (MoveFileExW(get_path(L"new"), get_path(L"doc"), MOVEFILE_REPLACE_EXISTING)) {
        report("MoveFileEx replaced a file that is in use");
        make_file(L"new", "another");
    }

    h = open_file(L"new", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);

    if (rename_to(h, L"doc", RENAME_REPLACE | RENAME_POSIX))
        report("a POSIX rename replaced a file that is in use");

    CloseHandle(h);
    CloseHandle(user);

    if (!has_content(L"doc", "the document"))
        report("the document has other data");

    make_file(L"new", "another");

    user = open_file(L"doc", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    h = open_file(L"new", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!rename_to(h, L"doc", RENAME_REPLACE | RENAME_POSIX))
        report("a POSIX rename over a file whose user allows it: error %lu", GetLastError());

    CloseHandle(h);

    if (!has_at(user, 0, "the document", 12))
        report("the replaced file's user lost its data");

    CloseHandle(user);

    if (!has_content(L"doc", "another"))
        report("the new file isn't there");
}

// What rm -r, git and package managers use for read-only files.
void check_delete_read_only(void) {
    DWORD flags = DISPOSE_DELETE | DISPOSE_POSIX | DISPOSE_IGNORE_READONLY;
    HANDLE h;

    make_file(L"readonly", "x");
    SetFileAttributesW(get_path(L"readonly"), FILE_ATTRIBUTE_READONLY);

    if (DeleteFileW(get_path(L"readonly")))
        report("DeleteFile deleted a read-only file");

    h = open_file(L"readonly", DELETE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!SetFileInformationByHandle(h, INFO_DISPOSITION_EX, &flags, sizeof(flags)))
        report("deleting it whatever its attribute: error %lu", GetLastError());

    CloseHandle(h);

    if (GetFileAttributesW(get_path(L"readonly")) != INVALID_FILE_ATTRIBUTES)
        report("it is still there");
}

// A file can become a hidden one when it is overwritten; a hidden one isn't overwritten by accident.
void check_overwrite_hidden(void) {
    HANDLE h;

    make_file(L"hide", "x");

    h = open_file(L"hide", GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, FILE_ATTRIBUTE_HIDDEN);

    CloseHandle(h);

    if (!(GetFileAttributesW(get_path(L"hide")) & FILE_ATTRIBUTE_HIDDEN))
        report("the file isn't hidden");

    h = CreateFileW(get_path(L"hide"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, 0, NULL);

    if (h != INVALID_HANDLE_VALUE) {
        report("a hidden file was overwritten by one that isn't");
        CloseHandle(h);
    }
}

// Windows sets these two itself: from a caller they mean nothing, and a plain file must stay readable.
void check_attributes_of_others(void) {
    FILE_BASIC_INFO b = { .FileAttributes = FILE_ATTRIBUTE_ARCHIVE | FILE_ATTRIBUTE_REPARSE_POINT |
                          FILE_ATTRIBUTE_SPARSE_FILE };

    HANDLE h;
    DWORD atts;

    make_file(L"atts", "plain");

    h = open_file(L"atts", FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

    SetFileInformationByHandle(h, FileBasicInfo, &b, sizeof(b));
    CloseHandle(h);

    atts = GetFileAttributesW(get_path(L"atts"));

    if (atts & (FILE_ATTRIBUTE_REPARSE_POINT | FILE_ATTRIBUTE_SPARSE_FILE))
        report("a plain file has attributes %lx", atts);

    if (!has_content(L"atts", "plain"))
        report("its data is gone");
}

// What a file held before someone emptied it doesn't come back when it grows, also not from the cache.
void check_emptied_while_open(void) {
    HANDLE h = open_file(L"emptied", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0), other;
    OVERLAPPED at = { .Offset = 60 * 4096 };
    DWORD n;

    fill_pages(h, 64, 'a');

    other = open_file(L"emptied", GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    if (GetFileSize(h, NULL) != 0)
        report("the emptied file has %lu bytes", GetFileSize(h, NULL));

    if (!WriteFile(h, "b", 1, &n, &at))
        report("writing to it: error %lu", GetLastError());

    check_pages(h, 0, 60, 0, "the emptied file");
    CloseHandle(other);
    CloseHandle(h);
}

typedef struct {
    const char* what;
    ULONG class;
    const wchar_t* name;
} name_request;

// names: how many the file had; the second one stays.
static void check_new_name(const name_request* request, int names) {
    HANDLE h = open_file(L"deleted", GENERIC_READ | GENERIC_WRITE | DELETE, SHARE_ALL, OPEN_EXISTING, 0);
    IO_STATUS_BLOCK iosb;
    uint64_t out[64];
    NTSTATUS status;

    if (!DeleteFileW(get_path(L"deleted")))
        report("deleting it: error %lu", GetLastError());

    // (the answer may be anything)
    NtQueryInformationFile(h, &iosb, out, sizeof(out), NT_LINKS);
    NtQueryInformationFile(h, &iosb, out, sizeof(out), NT_LINK_IDS);

    status = set_name(h, request->class, request->name, false);

    // with a name left it's still a file, so it can have one more
    if (request->class == NT_LINK && names == 2) {
        if (status < 0)
            report("%s of a deleted file with another name: %08lx", request->what, status);
        else if (!has_content(request->name, "x"))
            report("the new name of a deleted file doesn't have its contents");
    } else if (status >= 0)
        report("%s of a deleted file with %d names worked", request->what, names);

    CloseHandle(h);
    DeleteFileW(get_path(request->name));

    if (GetFileAttributesW(get_path(L"deleted")) != INVALID_FILE_ATTRIBUTES)
        report("the file is still there after %s", request->what);
}

// A handle to a file that somebody else has deleted: nothing gives it a name again.
void check_deleted_file(void) {
    static const name_request requests[] = {
        { "rename in its folder", NT_RENAME, L"came back" },
        { "rename to another folder", NT_RENAME, L"elsewhere\\came back" },
        { "link", NT_LINK, L"came back" },
    };

    CreateDirectoryW(get_path(L"elsewhere"), NULL);

    for (size_t i = 0; i < ARRAYSIZE(requests); i++) {
        make_file(L"deleted", "x");
        check_new_name(&requests[i], 1);
    }

    for (size_t i = 0; i < ARRAYSIZE(requests); i++) {
        make_file(L"deleted", "x");

        if (!CreateHardLinkW(get_path(L"its other name"), get_path(L"deleted"), NULL)) {
            DeleteFileW(get_path(L"deleted"));

            return; // there are no links here
        }

        check_new_name(&requests[i], 2);

        if (!has_content(L"its other name", "x"))
            report("its other name lost the file after %s", requests[i].what);

        DeleteFileW(get_path(L"its other name"));
    }
}

// A file is there until its last handle is closed, whichever of its names that is by.
void check_deleted_by_both_names(void) {
    HANDLE one, two;

    make_file(L"one name", "still here");

    if (!CreateHardLinkW(get_path(L"two names"), get_path(L"one name"), NULL)) {
        DeleteFileW(get_path(L"one name"));

        return; // there are no links here
    }

    one = open_file(L"one name", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);
    two = open_file(L"two names", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!DeleteFileW(get_path(L"one name")) || !DeleteFileW(get_path(L"two names")))
        report("deleting both names: error %lu", GetLastError());

    CloseHandle(one);

    if (!has_at(two, 0, "still here", 10))
        report("its data went with the handle by the other name");

    write_at(two, 100000, "more", 4);
    FlushFileBuffers(two);

    if (!has_at(two, 100000, "more", 4))
        report("what was written after that isn't there");

    set_size(two, 5);
    set_size(two, 5000);

    if (!has_at(two, 0, "still\0\0", 7))
        report("it was cut to 5 bytes, but holds something else");

    CloseHandle(two);
}

typedef enum { DELETE_THE_OLD_WAY, DELETE_AS_IT_CLOSES, DELETE_AT_ONCE } way;

static const char* const ways[] = { "the old way", "as it closes", "at once" };

static bool exists(const wchar_t* name) {
    return GetFileAttributesW(get_path(name)) != INVALID_FILE_ATTRIBUTES;
}

static HANDLE open_to_delete(const wchar_t* name, way how) {
    HANDLE h = open_file(name, GENERIC_READ | DELETE, SHARE_ALL, OPEN_EXISTING,
                         how == DELETE_AS_IT_CLOSES ? FILE_FLAG_DELETE_ON_CLOSE : 0);
    DWORD posix = DISPOSE_DELETE | DISPOSE_POSIX;
    FILE_DISPOSITION_INFO old = { TRUE };
    bool done = true;

    if (how == DELETE_THE_OLD_WAY)
        done = SetFileInformationByHandle(h, FileDispositionInfo, &old, sizeof(old));
    else if (how == DELETE_AT_ONCE)
        done = SetFileInformationByHandle(h, INFO_DISPOSITION_EX, &posix, sizeof(posix));

    if (!done)
        report("deleting %ls (%d): error %lu", name, how, GetLastError());

    return h;
}

static bool make_two_names(void) {
    DeleteFileW(get_path(L"one name"));
    DeleteFileW(get_path(L"two names"));
    make_file(L"one name", "still here");

    return CreateHardLinkW(get_path(L"two names"), get_path(L"one name"), NULL);
}

// It's a name that is deleted, not the file: the others can be opened meanwhile, and be deleted, too.
void check_one_name_deleted(void) {
    for (way how = DELETE_THE_OLD_WAY; how <= DELETE_AT_ONCE; how++) {
        HANDLE one, two;
        FILE_STANDARD_INFO info = { 0 };

        if (!make_two_names())
            return; // there are no links here

        // One goes while the other is open.
        two = open_file(L"two names", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
        one = open_to_delete(L"one name", how);

        GetFileInformationByHandleEx(two, FileStandardInfo, &info, sizeof(info));

        if (info.DeletePending)
            report("%s: the other name's handle says that it is being deleted", ways[how]);

        if (info.NumberOfLinks != (how == DELETE_AS_IT_CLOSES ? 2 : 1))
            report("%s: it says that there are %lu links", ways[how], info.NumberOfLinks);

        if (!has_content(L"two names", "still here"))
            report("%s: the other name can't be opened meanwhile: error %lu", ways[how], GetLastError());

        CloseHandle(one);

        if (exists(L"one name"))
            report("%s: the name is there until the other one's handle is closed", ways[how]);

        CloseHandle(two);

        if (exists(L"one name") || !has_content(L"two names", "still here"))
            report("%s: deleting one name left %d and %d", ways[how], exists(L"one name"), exists(L"two names"));

        // Both go, each by a handle of its own.
        for (way other = DELETE_THE_OLD_WAY; other <= DELETE_AT_ONCE; other++) {
            if (!make_two_names())
                return;

            one = open_to_delete(L"one name", how);
            two = open_to_delete(L"two names", other);

            CloseHandle(one);
            CloseHandle(two);

            if (exists(L"one name") || exists(L"two names"))
                report("%s, the other %s: deleting both left %d and %d", ways[how], ways[other], exists(L"one name"),
                       exists(L"two names"));
        }
    }

    DeleteFileW(get_path(L"one name"));
    DeleteFileW(get_path(L"two names"));
}

// Who has a file open to delete it by one name doesn't take what was written from its other name, if the first one is
// somebody else's by then.
void check_replaced_before_deleted(void) {
    for (way how = DELETE_THE_OLD_WAY; how <= DELETE_AT_ONCE; how++) {
        HANDLE h, usurper;

        if (!make_two_names())
            return; // there are no links here

        make_file(L"usurper", "another");

        h = open_file(L"one name", GENERIC_READ | GENERIC_WRITE | DELETE, SHARE_ALL, OPEN_EXISTING,
                      how == DELETE_AS_IT_CLOSES ? FILE_FLAG_DELETE_ON_CLOSE : 0);
        write_at(h, 0, "written now", 11);

        usurper = open_file(L"usurper", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);

        if (!rename_to(usurper, L"one name", RENAME_REPLACE | RENAME_POSIX))
            report("replacing it: error %lu", GetLastError());

        CloseHandle(usurper);

        if (how != DELETE_AS_IT_CLOSES) {
            DWORD flags = DISPOSE_DELETE | (how == DELETE_AT_ONCE ? DISPOSE_POSIX : 0);

            SetFileInformationByHandle(h, INFO_DISPOSITION_EX, &flags, sizeof(flags));
        }

        CloseHandle(h);

        if (!has_content(L"one name", "another"))
            report("deleted %s: the file that took its name is gone", ways[how]);

        if (!has_content(L"two names", "written now"))
            report("deleted %s: its other name lost what was written", ways[how]);

        DeleteFileW(get_path(L"one name"));
        DeleteFileW(get_path(L"two names"));
        DeleteFileW(get_path(L"usurper"));
    }
}

static HANDLE open_by_id(const wchar_t* name) {
    BY_HANDLE_FILE_INFORMATION info = { 0 };
    FILE_ID_DESCRIPTOR id = { .dwSize = sizeof(id), .Type = FileIdType };
    HANDLE h = open_file(name, GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0), by_id;

    GetFileInformationByHandle(h, &info);
    id.FileId.LowPart = info.nFileIndexLow;
    id.FileId.HighPart = (LONG)info.nFileIndexHigh;
    by_id = OpenFileById(h, &id, GENERIC_READ, SHARE_ALL, NULL, 0);
    CloseHandle(h);

    return by_id;
}

// The file's only name is deleted by one handle, while another is open that doesn't have the name.
void check_only_name_deleted(void) {
    enum { BY_ID, BY_A_NAME_THAT_IS_GONE, BY_THE_NAME, KINDS };
    static const char* const kinds[] = { "by its ID", "by a name that's gone", "by the name" };

    for (int kind = 0; kind < KINDS; kind++) {
        for (way how = DELETE_THE_OLD_WAY; how <= DELETE_AT_ONCE; how++) {
            HANDLE other, h;
            FILE_STANDARD_INFO info = { 0 };
            DWORD error;

            if (!make_two_names())
                return; // there are no links here

            other = kind == BY_ID ? open_by_id(L"one name")
                                  : open_file(kind == BY_THE_NAME ? L"one name" : L"two names", GENERIC_READ, SHARE_ALL,
                                              OPEN_EXISTING, 0);

            CloseHandle(open_to_delete(L"two names", DELETE_AT_ONCE));

            CloseHandle(open_to_delete(L"one name", how));

            h = CreateFileW(get_path(L"one name"), GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);
            error = h == INVALID_HANDLE_VALUE ? GetLastError() : 0;
            GetFileInformationByHandleEx(other, FileStandardInfo, &info, sizeof(info));

            // a name is there as long as a handle by it is, and the file's last one as long as one by its ID
            if (error != (kind != BY_A_NAME_THAT_IS_GONE && how != DELETE_AT_ONCE ? ERROR_ACCESS_DENIED : ERROR_FILE_NOT_FOUND))
                report("open %s, deleted %s: opening the name: error %lu", kinds[kind], ways[how], error);

            if (!info.DeletePending || info.NumberOfLinks)
                report("open %s, deleted %s: the handle says %s, %lu links", kinds[kind], ways[how],
                       info.DeletePending ? "deleted" : "not deleted", info.NumberOfLinks);

            if (!error)
                CloseHandle(h);

            CloseHandle(other);

            if (exists(L"one name"))
                report("open %s, deleted %s: the name is still there", kinds[kind], ways[how]);
        }
    }
}

// A link that replaces a name of the same file changes nothing, also when the name the file was opened by is gone.
void check_link_over_its_own_name(void) {
    for (int gone = 0; gone < 2; gone++) {
        BY_HANDLE_FILE_INFORMATION info = { 0 };
        NTSTATUS status;
        HANDLE h;

        make_file(L"opened by", "still here");

        if (!CreateHardLinkW(get_path(L"replaced"), get_path(L"opened by"), NULL)) {
            DeleteFileW(get_path(L"opened by"));

            return; // there are no links here
        }

        h = open_file(L"opened by", GENERIC_READ | DELETE, SHARE_ALL, OPEN_EXISTING, 0);

        if (gone && !DeleteFileW(get_path(L"opened by")))
            report("deleting the name it's open by: error %lu", GetLastError());

        status = set_name(h, NT_LINK, L"replaced", true);

        if (status < 0)
            report("linking it (%d): %08lx", gone, status);

        if (!GetFileInformationByHandle(h, &info) || info.nNumberOfLinks != (gone ? 1 : 2))
            report("%lu links (%d)", info.nNumberOfLinks, gone);

        CloseHandle(h);

        if (!has_content(L"replaced", "still here"))
            report("its contents are gone (%d)", gone);

        DeleteFileW(get_path(L"opened by"));
        DeleteFileW(get_path(L"replaced"));
    }
}

// Who has a file open and lets nobody write to it keeps its contents, also from those who empty it as they open it.
void check_emptied_against_the_sharing(void) {
    static const DWORD how[] = { CREATE_ALWAYS, TRUNCATE_EXISTING };
    HANDLE user, h;

    make_file(L"being read", "contents");

    user = open_file(L"being read", GENERIC_READ, FILE_SHARE_READ, OPEN_EXISTING, 0);

    for (int i = 0; i < 2; i++) {
        h = CreateFileW(get_path(L"being read"), i ? GENERIC_WRITE : GENERIC_READ, SHARE_ALL, NULL, how[i], 0, NULL);

        if (h != INVALID_HANDLE_VALUE) {
            report("a file that's shared for reading only was emptied (%d)", i);
            CloseHandle(h);
        } else if (GetLastError() != ERROR_SHARING_VIOLATION)
            report("emptying it (%d): error %lu", i, GetLastError());
    }

    if (!has_at(user, 0, "contents", 8))
        report("its contents are gone");

    CloseHandle(user);

    // whoever has emptied it counts with the access that they asked for: others may write then
    user = open_file(L"being read", GENERIC_READ, SHARE_ALL, CREATE_ALWAYS, 0);
    h = CreateFileW(get_path(L"being read"), GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        report("who emptied it to read it counts as a writer: error %lu", GetLastError());
    else
        CloseHandle(h);

    CloseHandle(user);
}

// Until its last handle is closed a deleted file has its name. Programs that make a new one try again on "access denied",
// but not if they're told that the file exists.
void check_new_file_named_as_a_deleted_one(void) {
    FILE_DISPOSITION_INFO gone = { .DeleteFile = TRUE };
    HANDLE user, h;

    make_file(L"going", "x");

    user = open_file(L"going", GENERIC_READ | DELETE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!SetFileInformationByHandle(user, FileDispositionInfo, &gone, sizeof(gone)))
        report("deleting it: error %lu", GetLastError());

    h = CreateFileW(get_path(L"going"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_NEW, 0, NULL);

    if (h != INVALID_HANDLE_VALUE) {
        report("a second file of that name was made");
        CloseHandle(h);
    } else if (GetLastError() != ERROR_ACCESS_DENIED)
        report("a new file while it's being deleted: error %lu", GetLastError());

    CloseHandle(user);

    h = open_file(L"going", GENERIC_WRITE, SHARE_ALL, CREATE_NEW, 0);

    CloseHandle(h);
}

static NTSTATUS dispose(HANDLE h, ULONG flags) {
    IO_STATUS_BLOCK iosb;

    return NtSetInformationFile(h, &iosb, &flags, sizeof(flags), NT_DISPOSITION_EX);
}

// A deletion can be taken back until the handle is closed. After that the others are told that the file is gone.
void check_deletion_taken_back(void) {
    HANDLE other, h;
    NTSTATUS status;

    make_file(L"kept", "kept");

    other = open_file(L"kept", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    h = open_file(L"kept", DELETE, SHARE_ALL, OPEN_EXISTING, 0);

    if (dispose(h, DISPOSE_DELETE | DISPOSE_POSIX) < 0 || (status = dispose(h, 0)) < 0)
        report("deleting it and taking that back failed");

    CloseHandle(h);
    CloseHandle(other);

    if (!has_content(L"kept", "kept"))
        report("the file is gone though its deletion was taken back");

    other = open_file(L"kept", GENERIC_READ | DELETE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!DeleteFileW(get_path(L"kept")))
        report("deleting it: error %lu", GetLastError());

    for (ULONG flags = 0; flags < 2; flags++) {
        status = dispose(other, flags);

        if (status != STATUS_FILE_DELETED)
            report("deletion %lu of a file that is gone: %08lx", flags, status);
    }

    CloseHandle(other);
    make_file(L"kept", "another");

    if (!has_content(L"kept", "another"))
        report("a new file of its name was deleted with it");
}

// Programs tell by the error whether a folder is in the way.
void check_new_file_named_as_a_folder(void) {
    HANDLE h;

    CreateDirectoryW(get_path(L"a folder"), NULL);

    h = CreateFileW(get_path(L"a folder"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_NEW, 0, NULL);

    if (h != INVALID_HANDLE_VALUE || GetLastError() != ERROR_ACCESS_DENIED)
        report("a new file: error %lu", GetLastError());

    if (CreateDirectoryW(get_path(L"a folder"), NULL) || GetLastError() != ERROR_ALREADY_EXISTS)
        report("a new folder: error %lu", GetLastError());

    RemoveDirectoryW(get_path(L"a folder"));
}

// It can't be kept when its file is deleted, but whoever tries isn't told.
void check_stream_of_a_file_that_goes(void) {
    HANDLE file, stream;
    NTSTATUS status;

    make_file(L"goes", "file");
    make_file(L"goes:stream", "stream");

    file = open_file(L"goes", DELETE, SHARE_ALL, OPEN_EXISTING, 0);
    stream = open_file(L"goes:stream", DELETE | GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    if ((status = dispose(file, DISPOSE_DELETE)) < 0)
        report("deleting the file: %08lx", status);

    CloseHandle(file);

    if ((status = dispose(stream, 0)) < 0)
        report("keeping the stream: %08lx", status);

    CloseHandle(stream);

    if (GetFileAttributesW(get_path(L"goes")) != INVALID_FILE_ATTRIBUTES)
        report("the file is still there");
}
