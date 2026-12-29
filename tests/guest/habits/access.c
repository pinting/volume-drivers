// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for access rights.

#include "habits.h"

static HANDLE create_with_acl(const wchar_t* name, const wchar_t* sddl, DWORD access, bool folder) {
    SECURITY_ATTRIBUTES sa = { .nLength = sizeof(sa) };
    HANDLE h = INVALID_HANDLE_VALUE;

    if (!ConvertStringSecurityDescriptorToSecurityDescriptorW(sddl, SDDL_REVISION_1, &sa.lpSecurityDescriptor, NULL)) {
        report("%ls: error %lu", sddl, GetLastError());

        return h;
    }

    if (!folder)
        h = CreateFileW(get_path(name), access, SHARE_ALL, &sa, CREATE_NEW, 0, NULL);

    if (folder ? !CreateDirectoryW(get_path(name), &sa) : h == INVALID_HANDLE_VALUE)
        report("creating %ls: error %lu", name, GetLastError());

    LocalFree(sa.lpSecurityDescriptor);

    return h;
}

static void check_acl(const wchar_t* name, const wchar_t* want) {
    static uint64_t sd[512];
    wchar_t* text = NULL;
    DWORD n;

    // GetNamedSecurityInfo would tidy it up
    if (!GetFileSecurityW(get_path(name), DACL_SECURITY_INFORMATION, sd, sizeof(sd), &n)) {
        report("reading the ACL of %ls: error %lu", name, GetLastError());

        return;
    }

    ConvertSecurityDescriptorToStringSecurityDescriptorW(sd, SDDL_REVISION_1, DACL_SECURITY_INFORMATION, &text, NULL);

    if (wcscmp(text, want))
        report("%ls has %ls instead of %ls", name, text, want);

    LocalFree(text);
}

static void set_acl(const wchar_t* name, const wchar_t* sddl) {
    PSECURITY_DESCRIPTOR sd;

    ConvertStringSecurityDescriptorToSecurityDescriptorW(sddl, SDDL_REVISION_1, &sd, NULL);

    if (!SetFileSecurityW(get_path(name), DACL_SECURITY_INFORMATION, sd))
        report("setting the ACL of %ls: error %lu", name, GetLastError());

    LocalFree(sd);
}

// Gives everybody access to one of our files or directories again, so that the test can read and
// delete it.
static void allow_everybody(const wchar_t* name) {
    set_acl(name, L"D:P(A;OICI;FA;;;WD)");
}

// A file created with an ACL only gets that one, without inheriting anything from its directory.
void check_acl_of_a_new_file(void) {
    static const wchar_t* const given[][2] = {
        { L"D:(A;;FA;;;BA)", L"D:(A;;FA;;;BA)" },
        { L"D:P(A;;FA;;;BA)", L"D:P(A;;FA;;;BA)" },
        { L"D:AI(A;;FA;;;BA)", L"D:(A;;FA;;;BA)" },
        { L"D:AR(A;;FA;;;BG)", L"D:(A;;FA;;;BG)" },
        { L"O:BA", L"D:AI(A;ID;FA;;;BA)(A;ID;FA;;;SY)(A;ID;0x1200a9;;;BU)" },
    };

    PSECURITY_DESCRIPTOR sd;

    // a directory whose entries get inherited in the way that Windows' own tools set them up
    create_with_acl(L"acl", L"D:P(A;OICI;FA;;;BA)", 0, true);
    ConvertStringSecurityDescriptorToSecurityDescriptorW(L"D:PAI(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)(A;OICI;0x1200a9;;;BU)",
                                                         SDDL_REVISION_1, &sd, NULL);

    SetSecurityDescriptorControl(sd, SE_DACL_AUTO_INHERIT_REQ, SE_DACL_AUTO_INHERIT_REQ);

    if (!SetFileSecurityW(get_path(L"acl"), DACL_SECURITY_INFORMATION, sd))
        report("setting the folder's ACL: error %lu", GetLastError());

    LocalFree(sd);
    make_file(L"acl\\plain", "x");
    check_acl(L"acl\\plain", L"D:AI(A;ID;FA;;;BA)(A;ID;FA;;;SY)(A;ID;0x1200a9;;;BU)");

    for (size_t i = 0; i < ARRAYSIZE(given); i++) {
        wchar_t name[32];

        swprintf(name, 32, L"acl\\f%d", (int)i);
        CloseHandle(create_with_acl(name, given[i][0], GENERIC_WRITE, false));
        check_acl(name, given[i][1]);
        allow_everybody(name);
    }

    create_with_acl(L"acl\\folder", L"D:(A;OICI;FA;;;BA)", 0, true);
    check_acl(L"acl\\folder", L"D:(A;OICI;FA;;;BA)");
    make_file(L"acl\\folder\\file", "x");

    if (GetFileAttributesW(get_path(L"acl\\folder\\file")) == INVALID_FILE_ATTRIBUTES)
        report("a file in it: error %lu", GetLastError());
}

static void set_privilege(const wchar_t* name, bool on) {
    TOKEN_PRIVILEGES tp = { .PrivilegeCount = 1, .Privileges[0].Attributes = on ? SE_PRIVILEGE_ENABLED : 0 };
    HANDLE token;

    if (!OpenProcessToken(GetCurrentProcess(), TOKEN_ADJUST_PRIVILEGES | TOKEN_QUERY, &token))
        return;

    LookupPrivilegeValueW(NULL, name, &tp.Privileges[0].Luid);
    AdjustTokenPrivileges(token, FALSE, &tp, 0, NULL, NULL);
    CloseHandle(token);
}

// If you're not allowed to delete a file, you can't replace it either.
void check_replace_without_the_right(void) {
    HANDLE h;

    set_privilege(L"SeBackupPrivilege", false);
    set_privilege(L"SeRestorePrivilege", false);
    // everybody can add files here, but nobody can delete those of others
    create_with_acl(L"drop", L"D:P(A;;0x1200af;;;WD)", 0, true);

    h = create_with_acl(L"drop\\theirs", L"D:P(A;;FR;;;WD)", GENERIC_READ, false);

    CloseHandle(h);

    h = create_with_acl(L"drop\\mine", L"D:P(A;;FA;;;WD)", GENERIC_WRITE | DELETE, false);

    write_at(h, 0, "mine", 4);

    if (rename_to(h, L"drop\\theirs", RENAME_REPLACE))
        report("a file that may not be deleted was replaced");
    else if (GetLastError() != ERROR_ACCESS_DENIED)
        report("replacing it: error %lu", GetLastError());

    CloseHandle(h);
    allow_everybody(L"drop");
    allow_everybody(L"drop\\theirs");
}

static bool can_open(const wchar_t* name, DWORD access, DWORD flags) {
    HANDLE h = CreateFileW(get_path(name), access, SHARE_ALL, NULL, OPEN_EXISTING, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return false;

    CloseHandle(h);

    return true;
}

// The right to delete children of a directory is enough, without any rights on the file. A backup
// can read files even if its user can't.
void check_rights_from_elsewhere(void) {
    HANDLE h;

    set_privilege(L"SeBackupPrivilege", false);
    set_privilege(L"SeRestorePrivilege", false);
    create_with_acl(L"mine", L"D:P(A;;FA;;;WD)", 0, true);
    CloseHandle(create_with_acl(L"mine\\closed", L"D:P(D;;FA;;;WD)", GENERIC_WRITE, false));
    CloseHandle(create_with_acl(L"mine\\closed2", L"D:P(D;;FR;;;WD)", GENERIC_WRITE, false));

    if (can_open(L"mine\\closed2", GENERIC_READ, 0) ||
        can_open(L"mine\\closed2", GENERIC_READ, FILE_FLAG_BACKUP_SEMANTICS))
        report("a closed file was opened");

    if (GetFileAttributesW(get_path(L"mine\\closed2")) == INVALID_FILE_ATTRIBUTES)
        report("the attributes of a closed file: error %lu", GetLastError());

    make_file(L"mine\\new", "new");

    h = open_file(L"mine\\new", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!rename_to(h, L"mine\\closed", RENAME_REPLACE))
        report("replacing a closed file in a folder of ours: error %lu", GetLastError());

    CloseHandle(h);
    set_privilege(L"SeBackupPrivilege", true);

    if (can_open(L"mine\\closed2", GENERIC_READ, 0))
        report("a closed file was opened without asking for a backup");

    if (!can_open(L"mine\\closed2", GENERIC_READ, FILE_FLAG_BACKUP_SEMANTICS))
        report("a backup can't read a closed file: error %lu", GetLastError());

    if (can_open(L"mine\\closed2", GENERIC_WRITE, FILE_FLAG_BACKUP_SEMANTICS))
        report("the right to back up let a file be written");

    set_privilege(L"SeBackupPrivilege", false);

    if (!DeleteFileW(get_path(L"mine\\closed2")))
        report("deleting a closed file in a folder of ours: error %lu", GetLastError());

    make_file(L"twice", "twice");

    if (!can_open(L"twice", GENERIC_READ, 0) || !has_content(L"twice", "twice"))
        report("a plain file");
}

// If you're only allowed to read a file, you can't truncate it by how you open it.
void check_emptied_without_the_right(void) {
    static const DWORD how[] = { CREATE_ALWAYS, TRUNCATE_EXISTING };
    HANDLE h;

    set_privilege(L"SeBackupPrivilege", false);
    set_privilege(L"SeRestorePrivilege", false);
    create_with_acl(L"readers", L"D:P(A;;0x1200af;;;WD)", 0, true);

    h = create_with_acl(L"readers\\theirs", L"D:P(A;;FA;;;WD)", GENERIC_WRITE, false);

    write_at(h, 0, "theirs", 6);
    CloseHandle(h);
    set_acl(L"readers\\theirs", L"D:P(A;;FR;;;WD)");

    for (int i = 0; i < 2; i++) {
        // callers need GENERIC_WRITE for TRUNCATE_EXISTING
        h = CreateFileW(get_path(L"readers\\theirs"), i ? GENERIC_WRITE : GENERIC_READ, SHARE_ALL, NULL, how[i], 0,
                        NULL);

        if (h != INVALID_HANDLE_VALUE) {
            report("a file that may only be read was emptied (%d)", i);
            CloseHandle(h);
        } else if (GetLastError() != ERROR_ACCESS_DENIED)
            report("emptying it (%d): error %lu", i, GetLastError());

        if (!has_content(L"readers\\theirs", "theirs"))
            report("its contents are gone (%d)", i);
    }

    allow_everybody(L"readers");
    allow_everybody(L"readers\\theirs");
}

static bool can_create(const wchar_t* name, DWORD flags) {
    HANDLE h = CreateFileW(get_path(name), GENERIC_WRITE | DELETE, SHARE_ALL, NULL, CREATE_NEW,
                           flags | FILE_FLAG_DELETE_ON_CLOSE, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return false;

    CloseHandle(h);

    return true;
}

// When restoring from a backup you can create files in a directory to which you have no access, if
// you say that it's a backup.
void check_restored_from_a_backup(void) {
    set_privilege(L"SeBackupPrivilege", false);
    set_privilege(L"SeRestorePrivilege", false);
    create_with_acl(L"nobody's", L"D:P(A;;0x1200a9;;;WD)", 0, true);

    if (can_create(L"nobody's\\file", FILE_FLAG_BACKUP_SEMANTICS))
        report("a file was made without the privilege");

    set_privilege(L"SeRestorePrivilege", true);

    if (can_create(L"nobody's\\file", 0))
        report("a file was made by who didn't say that it's a backup");

    if (!can_create(L"nobody's\\file", FILE_FLAG_BACKUP_SEMANTICS))
        report("a file from a backup: error %lu", GetLastError());

    set_privilege(L"SeRestorePrivilege", false);
    allow_everybody(L"nobody's");
}

static ACCESS_MASK get_effective_access(const wchar_t* name) {
    struct {
        LARGE_INTEGER id, times[4], sizes[2];
        ULONG attributes, tag, links;
        ACCESS_MASK access;
    } stat = { 0 };

    HANDLE h = open_file(name, FILE_READ_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);
    IO_STATUS_BLOCK iosb;
    NTSTATUS status = NtQueryInformationFile(h, &iosb, &stat, sizeof(stat), NT_STAT);

    if (status < 0)
        report("asking for it: %08lx", status);

    CloseHandle(h);

    return stat.access;
}

// WSL derives a file's permissions from what its user is allowed to do with it, rather than from
// the access rights of the handle.
void check_effective_access(void) {
    ACCESS_MASK access;

    CloseHandle(create_with_acl(L"all may be done", L"D:P(A;;FA;;;WD)", GENERIC_WRITE, false));
    CloseHandle(create_with_acl(L"to be read", L"D:P(A;;FR;;;WD)", GENERIC_READ, false));

    access = get_effective_access(L"all may be done");

    if (access != FILE_ALL_ACCESS)
        report("where all is allowed it's %lx", access);

    access = get_effective_access(L"to be read");

    if (!(access & FILE_READ_DATA) || access & (FILE_WRITE_DATA | FILE_EXECUTE))
        report("where reading is allowed it's %lx", access);

    allow_everybody(L"to be read");
}

NTSTATUS NTAPI NtSetSecurityObject(HANDLE, SECURITY_INFORMATION, PSECURITY_DESCRIPTOR);

#define BAD_ACL ((NTSTATUS)0xC0000077) // STATUS_INVALID_ACL
#define BAD_SID ((NTSTATUS)0xC0000078) // STATUS_INVALID_SID
#define BAD_DESCRIPTOR ((NTSTATUS)0xC0000079) // STATUS_INVALID_SECURITY_DESCR
#ifndef STATUS_INVALID_OWNER
#define STATUS_INVALID_OWNER ((NTSTATUS)0xC000005A)
#endif

typedef struct {
    SECURITY_DESCRIPTOR_RELATIVE sd;
    SID owner, group;
    ACL acl;
    ACCESS_ALLOWED_ACE ace; // includes the first part of the SID
} small_descriptor;

// Security descriptors with an invalid SID. It doesn't matter whether setting them succeeds, but
// the file has to be usable afterwards.
void check_wrong_descriptors(void) {
    static const struct {
        const char* what;
        size_t at;     // offset of the byte to change
        BYTE value;    // its new value
        SECURITY_INFORMATION info;
        NTSTATUS want;
    } wrong[] = {
        { "nothing wrong", offsetof(small_descriptor, group.Revision), 1, 6, 0 },
        { "the owner's revision", offsetof(small_descriptor, owner.Revision), 0xb1, 1, STATUS_INVALID_OWNER },
        { "the group's revision", offsetof(small_descriptor, group.Revision), 0xb1, 2, BAD_DESCRIPTOR },
        { "the group's length", offsetof(small_descriptor, group.SubAuthorityCount), 200, 2, BAD_SID },
        { "an entry's revision", offsetof(small_descriptor, ace.SidStart), 0xb1, 4, BAD_ACL },
        { "an entry's length", offsetof(small_descriptor, ace.Header.AceSize), 7, 4, BAD_ACL },
        { "the list's length", offsetof(small_descriptor, acl.AclSize), 3, 4, BAD_ACL },
        { "the list's revision", offsetof(small_descriptor, acl.AclRevision), 9, 4, BAD_ACL },
    };
    static const SID everyone = { SID_REVISION, 1, { SECURITY_WORLD_SID_AUTHORITY }, { SECURITY_WORLD_RID } };

    for (size_t i = 0; i < ARRAYSIZE(wrong); i++) {
        BYTE bytes[sizeof(small_descriptor) + 64] = { 0 }, now[1024];
        small_descriptor* d = (small_descriptor*)bytes;
        DWORD len;

        make_file(L"wrong rights", "");
        d->sd.Revision = SECURITY_DESCRIPTOR_REVISION;
        d->sd.Control = SE_SELF_RELATIVE | SE_DACL_PRESENT;
        d->sd.Owner = offsetof(small_descriptor, owner);
        d->sd.Group = offsetof(small_descriptor, group);
        d->sd.Dacl = offsetof(small_descriptor, acl);
        d->owner = d->group = everyone;
        d->acl.AclRevision = ACL_REVISION;
        d->acl.AclSize = sizeof(ACL) + offsetof(ACCESS_ALLOWED_ACE, SidStart) + sizeof(SID);
        d->acl.AceCount = 1;
        d->ace.Header.AceType = ACCESS_ALLOWED_ACE_TYPE;
        d->ace.Header.AceSize = offsetof(ACCESS_ALLOWED_ACE, SidStart) + sizeof(SID);
        d->ace.Mask = FILE_ALL_ACCESS;
        memcpy(&d->ace.SidStart, &everyone, sizeof(everyone));
        bytes[wrong[i].at] = wrong[i].value;

        HANDLE h = open_file(L"wrong rights", READ_CONTROL | WRITE_DAC | WRITE_OWNER, SHARE_ALL, OPEN_EXISTING, 0);
        NTSTATUS status = NtSetSecurityObject(h, wrong[i].info, bytes);

        CloseHandle(h);

        if (status != wrong[i].want)
            report("%s: %lx instead of %lx", wrong[i].what, status, wrong[i].want);

        if (!GetFileSecurityW(get_path(L"wrong rights"), 7, now, sizeof(now), &len))
            report("%s: reading the rights then: error %lu", wrong[i].what, GetLastError());

        if (!DeleteFileW(get_path(L"wrong rights")))
            report("%s: deleting the file then: error %lu", wrong[i].what, GetLastError());
    }
}
