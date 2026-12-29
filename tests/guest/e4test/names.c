// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "e4test.h"

static const struct {
    const wchar_t* name;
    const char* text;
} cases[] = {
    { L"日本語の書き込み", "jp" },
    { L"emoji_🚀🎉", "emoji" },
    { L"e\x0301" L"_comb", "comb" },
    { L"\x00e9" L"_pre", "pre" },
    { L"a\xF03A" L"b", "colon" },
    { L"q\xF03F", "qmark" },
    { L"s\xF02A", "star" },
    { L"p\xF07C", "pipe" },
    { L"lt\xF03C" L"gt\xF03E", "ltgt" },
    { L"qt\xF022", "quote" },
    { L"bs\xF05C", "bslash" },
    { L"ctl\xF001\xF01F", "ctl" },
    { L"bad_\xDCFF\xDCFE", "badutf8" },
    { L"lone_\xDCC3", "lone" },
    { L"CON", "con" },
    { L"NUL", "nul" },
    { L"AUX", "aux" },
    { L"COM1", "com1" },
    { L"LPT9.log", "lpt9" },
    { L"dot.", "dot" },
    { L"space ", "space" },
    { L" lead", "lead" },
    { L"...", "dots3" },
    { L"sib", "lower" },
};

// Opens a name case-sensitively, which CreateFile can't do. Returns INVALID_HANDLE_VALUE on
// failure.
static HANDLE open_exactly(HANDLE dir, const wchar_t* name, ACCESS_MASK access, ULONG disposition) {
    USHORT length = (USHORT)(wcslen(name) * sizeof(wchar_t));
    UNICODE_STRING string = { .Buffer = (PWSTR)name, .Length = length, .MaximumLength = length };
    OBJECT_ATTRIBUTES attributes;
    IO_STATUS_BLOCK iosb;
    HANDLE h;
    NTSTATUS status;

    InitializeObjectAttributes(&attributes, &string, 0, dir, NULL); // don't use OBJ_CASE_INSENSITIVE

    status = NtCreateFile(&h, access | SYNCHRONIZE, &attributes, &iosb, NULL, FILE_ATTRIBUTE_NORMAL,
                          FILE_SHARE_READ | FILE_SHARE_WRITE, disposition, FILE_SYNCHRONOUS_IO_NONALERT, NULL, 0);

    return status < 0 ? INVALID_HANDLE_VALUE : h;
}

static void create_cases(HANDLE dir) {
    for (size_t i = 0; i < ARRAYSIZE(cases); i++) {
        HANDLE h = open_exactly(dir, cases[i].name, GENERIC_WRITE, FILE_OVERWRITE_IF);

        if (h == INVALID_HANDLE_VALUE)
            fail("nt create %ls", cases[i].name);

        write_at(h, 0, cases[i].text, (DWORD)strlen(cases[i].text), "write name case");
        CloseHandle(h);
    }
}

static void check_cases(HANDLE dir) {
    for (size_t i = 0; i < ARRAYSIZE(cases); i++) {
        HANDLE h = open_exactly(dir, cases[i].name, GENERIC_READ, FILE_OPEN);
        char buf[64] = { 0 };
        DWORD got = 0;

        if (h == INVALID_HANDLE_VALUE)
            fail("nt open %ls", cases[i].name);

        if (!ReadFile(h, buf, sizeof(buf) - 1, &got, NULL))
            die("read name case");

        CloseHandle(h);

        if (strcmp(buf, cases[i].text))
            fail("content %ls: got %s want %s", cases[i].name, buf, cases[i].text);
    }
}

static wchar_t* repeat(wchar_t* name, wchar_t character, int times) {
    for (int i = 0; i < times; i++)
        name[i] = character;

    name[times] = 0;

    return name;
}

int run_names(int argc, wchar_t** argv) {
    wchar_t base[512], path[PATH_SIZE], renamed[PATH_SIZE], ascii[PATH_SIZE], utf8[PATH_SIZE], name[260];
    HANDLE dir, h;

    swprintf(base, 512, L"\\\\?\\%ls", argv[0]);
    CreateDirectoryW(base, NULL);

    dir = open_file(base, FILE_LIST_DIRECTORY | FILE_ADD_FILE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING,
                    FILE_FLAG_BACKUP_SEMANTICS);

    create_cases(dir);

    // Names of 255 bytes, one in ASCII, and one with 127 two-byte characters in UTF-8 plus a
    // single-byte one.
    join(ascii, base, repeat(name, L'w', 255));
    write_text(ascii, "len255", FILE_FLAG_POSIX_SEMANTICS);
    join(utf8, base, wcscat(repeat(name, 0x00FC, 127), L"z"));
    write_text(utf8, "u255", FILE_FLAG_POSIX_SEMANTICS);

    h = open_exactly(dir, repeat(name, L'x', 256), GENERIC_WRITE, FILE_OVERWRITE_IF);

    if (h != INVALID_HANDLE_VALUE)
        fail("256-byte name was allowed");

    check_cases(dir);
    CloseHandle(dir);

    // renaming that only changes the case
    if (!MoveFileW(join(path, base, L"sib"), join(renamed, base, L"SIB")))
        die("case-only rename sib->SIB");

    expect_text(renamed, "lower", 0);
    expect_text(ascii, "len255", FILE_FLAG_POSIX_SEMANTICS);
    expect_text(utf8, "u255", FILE_FLAG_POSIX_SEMANTICS);

    printf("NAMES_OK\n");

    return 0;
}
