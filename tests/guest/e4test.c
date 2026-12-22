// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi
//
// e4test: guest-side exerciser for WinExt4's ext4-specific tests (E3..E13).

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winioctl.h>
#include <winternl.h>
#include <stdio.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <stdbool.h>

typedef NTSTATUS(NTAPI* fn_NtQueryInformationFile)(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, ULONG);
typedef NTSTATUS(NTAPI* fn_NtSetInformationFile)(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, ULONG);
typedef NTSTATUS(NTAPI* fn_NtQueryEaFile)(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, BOOLEAN, PVOID, ULONG, PULONG, BOOLEAN);
typedef NTSTATUS(NTAPI* fn_NtSetEaFile)(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG);
typedef NTSTATUS(NTAPI* fn_NtCreateFile)(PHANDLE, ACCESS_MASK, POBJECT_ATTRIBUTES, PIO_STATUS_BLOCK, PLARGE_INTEGER,
                                         ULONG, ULONG, ULONG, ULONG, PVOID, ULONG);

static fn_NtQueryInformationFile pNtQueryInfo;
static fn_NtSetInformationFile pNtSetInfo;
static fn_NtQueryEaFile pNtQueryEa;
static fn_NtSetEaFile pNtSetEa;
static fn_NtCreateFile pNtCreateFile;

static void init_nt(void) {
    HMODULE nt = GetModuleHandleW(L"ntdll.dll");
    pNtQueryInfo = (fn_NtQueryInformationFile)(void*)GetProcAddress(nt, "NtQueryInformationFile");
    pNtSetInfo = (fn_NtSetInformationFile)(void*)GetProcAddress(nt, "NtSetInformationFile");
    pNtQueryEa = (fn_NtQueryEaFile)(void*)GetProcAddress(nt, "NtQueryEaFile");
    pNtSetEa = (fn_NtSetEaFile)(void*)GetProcAddress(nt, "NtSetEaFile");
    pNtCreateFile = (fn_NtCreateFile)(void*)GetProcAddress(nt, "NtCreateFile");
}

static void die(const char* what) {
    fprintf(stderr, "FAIL %s: win32=%lu\n", what, GetLastError());
    exit(2);
}

static void die_nt(const char* what, NTSTATUS st) {
    fprintf(stderr, "FAIL %s: ntstatus=0x%08lx\n", what, (unsigned long)st);
    exit(2);
}

static void fill_pat(uint8_t* buf, size_t len, uint64_t seed) {
    uint64_t x = seed * 0x9E3779B97F4A7C15ULL + 1;
    for (size_t i = 0; i < len; i++) {
        x ^= x >> 12;
        x ^= x << 25;
        x ^= x >> 27;
        buf[i] = (uint8_t)((x * 0x2545F4914F6CDD1DULL) >> 56);
    }
}

static void write_file_str(const wchar_t* path, const char* data, DWORD flags) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, flags, NULL);
    if (h == INVALID_HANDLE_VALUE) {
        fprintf(stderr, "FAIL create %ls: win32=%lu\n", path, GetLastError());
        exit(2);
    }
    DWORD w = 0, len = (DWORD)strlen(data);
    if (len && (!WriteFile(h, data, len, &w, NULL) || w != len)) {
        fprintf(stderr, "FAIL write %ls: win32=%lu\n", path, GetLastError());
        CloseHandle(h);
        exit(2);
    }
    CloseHandle(h);
}

static void check_file_str(const wchar_t* path, const char* want, DWORD flags) {
    HANDLE h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, flags, NULL);
    if (h == INVALID_HANDLE_VALUE) {
        fprintf(stderr, "FAIL open %ls: win32=%lu\n", path, GetLastError());
        exit(2);
    }
    char buf[256] = { 0 };
    DWORD r = 0;
    if (!ReadFile(h, buf, sizeof(buf) - 1, &r, NULL)) {
        fprintf(stderr, "FAIL read %ls: win32=%lu\n", path, GetLastError());
        CloseHandle(h);
        exit(2);
    }
    CloseHandle(h);
    if (r != strlen(want) || memcmp(buf, want, r) != 0) {
        fprintf(stderr, "FAIL content %ls: got %.*s want %s\n", path, (int)r, buf, want);
        exit(2);
    }
}

static void pwrite_at(HANDLE h, uint64_t off, const void* buf, DWORD len, const char* what) {
    LARGE_INTEGER li;
    li.QuadPart = (LONGLONG)off;
    if (!SetFilePointerEx(h, li, NULL, FILE_BEGIN))
        die(what);
    DWORD w = 0;
    if (!WriteFile(h, buf, len, &w, NULL) || w != len)
        die(what);
}

static void pread_at(HANDLE h, uint64_t off, void* buf, DWORD len, const char* what) {
    LARGE_INTEGER li;
    li.QuadPart = (LONGLONG)off;
    if (!SetFilePointerEx(h, li, NULL, FILE_BEGIN))
        die(what);
    DWORD r = 0;
    if (!ReadFile(h, buf, len, &r, NULL) || r != len)
        die(what);
}

/* ------------------------------------------------------------------------
 * names: E3 write round-trip
 * ------------------------------------------------------------------------ */
static HANDLE nt_open_cs(HANDLE dir, const wchar_t* name, ACCESS_MASK acc, ULONG disp) {
    UNICODE_STRING us;
    us.Buffer = (PWSTR)name;
    us.Length = us.MaximumLength = (USHORT)(wcslen(name) * sizeof(wchar_t));
    OBJECT_ATTRIBUTES oa;
    InitializeObjectAttributes(&oa, &us, 0 /* case-sensitive! */, dir, NULL);
    IO_STATUS_BLOCK iosb;
    HANDLE h = INVALID_HANDLE_VALUE;
    NTSTATUS st = pNtCreateFile(&h, acc | SYNCHRONIZE, &oa, &iosb, NULL, FILE_ATTRIBUTE_NORMAL,
                                FILE_SHARE_READ | FILE_SHARE_WRITE, disp, FILE_SYNCHRONOUS_IO_NONALERT, NULL, 0);
    if (st < 0)
        return INVALID_HANDLE_VALUE;
    return h;
}

static int cmd_names(const wchar_t* dir) {
    init_nt();
    wchar_t base[512], p[1024];
    swprintf(base, 512, L"\\\\?\\%ls", dir);
    CreateDirectoryW(base, NULL);
    HANDLE hdir = CreateFileW(base, FILE_LIST_DIRECTORY | FILE_ADD_FILE | SYNCHRONIZE,
                              FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING,
                              FILE_FLAG_BACKUP_SEMANTICS, NULL);
    if (hdir == INVALID_HANDLE_VALUE) die("open win_names dir");

    struct { const wchar_t* name; const char* val; } cases[] = {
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

    for (size_t i = 0; i < sizeof(cases) / sizeof(cases[0]); i++) {
        HANDLE h = nt_open_cs(hdir, cases[i].name, GENERIC_WRITE, FILE_OVERWRITE_IF);
        if (h == INVALID_HANDLE_VALUE) {
            fprintf(stderr, "FAIL nt create %ls\n", cases[i].name);
            return 2;
        }
        DWORD w = 0, len = (DWORD)strlen(cases[i].val);
        if (!WriteFile(h, cases[i].val, len, &w, NULL) || w != len) die("write name case");
        CloseHandle(h);
    }
    /* 255-byte ASCII name */
    wchar_t n255[260];
    for (int i = 0; i < 255; i++) n255[i] = L'w';
    n255[255] = 0;
    swprintf(p, 1024, L"%ls\\%ls", base, n255);
    write_file_str(p, "len255", FILE_FLAG_POSIX_SEMANTICS);

    /* 255-byte UTF-8 name (127 * 2-byte ü + 1 'z') */
    wchar_t u255[130];
    for (int i = 0; i < 127; i++) u255[i] = 0x00FC;
    u255[127] = L'z';
    u255[128] = 0;
    swprintf(p, 1024, L"%ls\\%ls", base, u255);
    write_file_str(p, "u255", FILE_FLAG_POSIX_SEMANTICS);

    /* 256-byte name must be refused */
    wchar_t n256[260];
    for (int i = 0; i < 256; i++) n256[i] = L'x';
    n256[256] = 0;
    HANDLE bad = nt_open_cs(hdir, n256, GENERIC_WRITE, FILE_OVERWRITE_IF);
    if (bad != INVALID_HANDLE_VALUE) {
        CloseHandle(bad);
        fprintf(stderr, "FAIL 256-byte name was allowed\n");
        return 2;
    }

    /* read back every file case-sensitively */
    for (size_t i = 0; i < sizeof(cases) / sizeof(cases[0]); i++) {
        HANDLE h = nt_open_cs(hdir, cases[i].name, GENERIC_READ, FILE_OPEN);
        if (h == INVALID_HANDLE_VALUE) {
            fprintf(stderr, "FAIL nt open %ls\n", cases[i].name);
            return 2;
        }
        char buf[64] = { 0 };
        DWORD r = 0;
        if (!ReadFile(h, buf, sizeof(buf) - 1, &r, NULL)) die("read name case");
        CloseHandle(h);
        if (r != strlen(cases[i].val) || memcmp(buf, cases[i].val, r) != 0) {
            fprintf(stderr, "FAIL content %ls: got %.*s want %s\n", cases[i].name, (int)r, buf, cases[i].val);
            return 2;
        }
    }
    CloseHandle(hdir);
    /* case-only rename: sib -> SIB */
    swprintf(p, 1024, L"%ls\\sib", base);
    wchar_t p2[1024];
    swprintf(p2, 1024, L"%ls\\SIB", base);
    if (!MoveFileW(p, p2)) die("case-only rename sib->SIB");
    check_file_str(p2, "lower", 0);
    swprintf(p, 1024, L"%ls\\%ls", base, n255);
    check_file_str(p, "len255", FILE_FLAG_POSIX_SEMANTICS);
    swprintf(p, 1024, L"%ls\\%ls", base, u255);
    check_file_str(p, "u255", FILE_FLAG_POSIX_SEMANTICS);

    printf("NAMES_OK\n");
    return 0;
}

/* ------------------------------------------------------------------------
 * dirs: E4 directory htree / churn / empty check / inline growth
 * ------------------------------------------------------------------------ */
static int count_entries(const wchar_t* dir) {
    wchar_t pat[1024];
    swprintf(pat, 1024, L"\\\\?\\%ls\\*", dir);
    WIN32_FIND_DATAW fd;
    HANDLE f = FindFirstFileExW(pat, FindExInfoBasic, &fd, FindExSearchNameMatch, NULL, FIND_FIRST_EX_LARGE_FETCH);
    if (f == INVALID_HANDLE_VALUE)
        die("FindFirstFileExW");
    int n = 0;
    do {
        if (!wcscmp(fd.cFileName, L".") || !wcscmp(fd.cFileName, L".."))
            continue;
        n++;
    } while (FindNextFileW(f, &fd));
    if (GetLastError() != ERROR_NO_MORE_FILES)
        die("FindNextFileW");
    FindClose(f);
    return n;
}

static int cmd_dirs(const wchar_t* dir, int count, bool long_names) {
    wchar_t base[512], p[1024], p2[1024];
    swprintf(base, 512, L"\\\\?\\%ls", dir);
    CreateDirectoryW(base, NULL);

    wchar_t pad[180];
    for (int i = 0; i < 160; i++) pad[i] = L'a' + (i % 26);
    pad[160] = 0;

    for (int i = 0; i < count; i++) {
        if (long_names)
            swprintf(p, 1024, L"%ls\\%ls_%08d", base, pad, i);
        else
            swprintf(p, 1024, L"%ls\\f_%06d", base, i);
        HANDLE h = CreateFileW(p, GENERIC_WRITE, 0, NULL, CREATE_NEW, FILE_ATTRIBUTE_NORMAL, NULL);
        if (h == INVALID_HANDLE_VALUE) {
            fprintf(stderr, "FAIL create #%d: win32=%lu\n", i, GetLastError());
            return 2;
        }
        CloseHandle(h);
    }

    int got = count_entries(dir);
    if (got != count) {
        fprintf(stderr, "FAIL enum after create: got %d want %d\n", got, count);
        return 2;
    }

    /* non-empty directory cannot be removed */
    if (RemoveDirectoryW(base)) {
        fprintf(stderr, "FAIL non-empty directory was removed\n");
        return 2;
    }
    if (GetLastError() != ERROR_DIR_NOT_EMPTY) {
        fprintf(stderr, "FAIL non-empty rmdir error %lu (want %lu)\n", GetLastError(), (unsigned long)ERROR_DIR_NOT_EMPTY);
        return 2;
    }

    /* delete every 2nd file, rename every 3rd remaining */
    int deleted = 0, renamed = 0;
    for (int i = 0; i < count; i++) {
        if (long_names)
            swprintf(p, 1024, L"%ls\\%ls_%08d", base, pad, i);
        else
            swprintf(p, 1024, L"%ls\\f_%06d", base, i);
        if (i % 2 == 0) {
            if (!DeleteFileW(p)) {
                fprintf(stderr, "FAIL delete #%d: win32=%lu\n", i, GetLastError());
                return 2;
            }
            deleted++;
        } else if (i % 3 == 0) {
            if (long_names)
                swprintf(p2, 1024, L"%ls\\r_%ls_%08d", base, pad, i);
            else
                swprintf(p2, 1024, L"%ls\\r_%06d", base, i);
            if (!MoveFileW(p, p2)) {
                fprintf(stderr, "FAIL rename #%d: win32=%lu\n", i, GetLastError());
                return 2;
            }
            renamed++;
        }
    }

    int expect = count - deleted;
    got = count_entries(dir);
    if (got != expect) {
        fprintf(stderr, "FAIL enum after churn: got %d want %d\n", got, expect);
        return 2;
    }

    /* spot-check lookups of kept and renamed entries */
    for (int i = 1; i < count; i += (count > 200 ? count / 100 : 2)) {
        if (i % 2 == 0) i++;
        if (i >= count) break;
        if (i % 3 == 0) {
            if (long_names) swprintf(p, 1024, L"%ls\\r_%ls_%08d", base, pad, i);
            else swprintf(p, 1024, L"%ls\\r_%06d", base, i);
        } else {
            if (long_names) swprintf(p, 1024, L"%ls\\%ls_%08d", base, pad, i);
            else swprintf(p, 1024, L"%ls\\f_%06d", base, i);
        }
        if (GetFileAttributesW(p) == INVALID_FILE_ATTRIBUTES) {
            fprintf(stderr, "FAIL lookup #%d (%ls): win32=%lu\n", i, p, GetLastError());
            return 2;
        }
    }

    /* empty directory check: create empty sub, fill, empty, delete */
    swprintf(p, 1024, L"%ls\\empty_sub", base);
    if (!CreateDirectoryW(p, NULL)) die("CreateDirectory empty_sub");
    swprintf(p2, 1024, L"%ls\\one", p);
    write_file_str(p2, "1", 0);
    if (RemoveDirectoryW(p)) { fprintf(stderr, "FAIL rmdir non-empty sub\n"); return 2; }
    if (!DeleteFileW(p2)) die("DeleteFile one");
    if (!RemoveDirectoryW(p)) die("RemoveDirectory empty_sub");

    printf("DIRS_OK created=%d deleted=%d renamed=%d remaining=%d\n", count, deleted, renamed, got);
    return 0;
}

/* ------------------------------------------------------------------------
 * files: E5 holes, truncate, deep extents, >4G on 1k, 16 TiB sparse
 * ------------------------------------------------------------------------ */
static int cmd_files(const wchar_t* dir, const wchar_t* mode) {
    wchar_t p[512];

    if (!wcscmp(mode, L"holes")) {
        swprintf(p, 512, L"%ls\\punched.bin", dir);
        HANDLE h = CreateFileW(p, GENERIC_READ | GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, NULL);
        if (h == INVALID_HANDLE_VALUE) die("create punched.bin");
        DWORD ret = 0;
        if (!DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &ret, NULL))
            die("FSCTL_SET_SPARSE");
        const DWORD total = 4 << 20;
        uint8_t* model = malloc(total);
        uint8_t* got = malloc(total);
        fill_pat(model, total, 77);
        pwrite_at(h, 0, model, total, "write punched.bin");
        struct { uint64_t a, b; } holes[] = {
            { 64 << 10, 512 << 10 },
            { (1 << 20) + 4096, (2 << 20) - 4096 },
            { (3 << 20) + 123, (3 << 20) + 131072 + 777 }, /* unaligned edges */
        };
        for (int i = 0; i < 3; i++) {
            FILE_ZERO_DATA_INFORMATION z;
            z.FileOffset.QuadPart = (LONGLONG)holes[i].a;
            z.BeyondFinalZero.QuadPart = (LONGLONG)holes[i].b;
            if (!DeviceIoControl(h, FSCTL_SET_ZERO_DATA, &z, sizeof(z), NULL, 0, &ret, NULL))
                die("FSCTL_SET_ZERO_DATA");
            memset(model + holes[i].a, 0, holes[i].b - holes[i].a);
        }
        /* query allocated ranges */
        FILE_ALLOCATED_RANGE_BUFFER q = { .FileOffset.QuadPart = 0, .Length.QuadPart = total };
        FILE_ALLOCATED_RANGE_BUFFER ranges[32];
        if (!DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, &q, sizeof(q), ranges, sizeof(ranges), &ret, NULL))
            die("FSCTL_QUERY_ALLOCATED_RANGES");
        int nr = (int)(ret / sizeof(ranges[0]));
        if (nr < 3) {
            fprintf(stderr, "FAIL allocated ranges count=%d (expected holes)\n", nr);
            return 2;
        }
        /* query retrieval pointers */
        STARTING_VCN_INPUT_BUFFER vcn = { .StartingVcn.QuadPart = 0 };
        uint8_t rpbuf[8192];
        if (!DeviceIoControl(h, FSCTL_GET_RETRIEVAL_POINTERS, &vcn, sizeof(vcn), rpbuf, sizeof(rpbuf), &ret, NULL))
            die("FSCTL_GET_RETRIEVAL_POINTERS");
        RETRIEVAL_POINTERS_BUFFER* rp = (RETRIEVAL_POINTERS_BUFFER*)rpbuf;
        bool saw_hole = false;
        for (DWORD i = 0; i < rp->ExtentCount; i++)
            if (rp->Extents[i].Lcn.QuadPart == -1) saw_hole = true;
        if (!saw_hole) {
            fprintf(stderr, "FAIL retrieval pointers showed no holes\n");
            return 2;
        }
        pread_at(h, 0, got, total, "read punched.bin");
        if (memcmp(model, got, total) != 0) {
            fprintf(stderr, "FAIL punched.bin content mismatch\n");
            return 2;
        }
        CloseHandle(h);
        free(model);
        free(got);
        printf("FILES_HOLES_OK ranges=%d extents=%lu\n", nr, (unsigned long)rp->ExtentCount);
        return 0;
    }

    if (!wcscmp(mode, L"truncate")) {
        swprintf(p, 512, L"%ls\\trunc.bin", dir);
        HANDLE h = CreateFileW(p, GENERIC_READ | GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, NULL);
        if (h == INVALID_HANDLE_VALUE) die("create trunc.bin");
        uint8_t* pat = malloc(300000);
        uint8_t* got = malloc(300000);
        fill_pat(pat, 300000, 88);
        pwrite_at(h, 0, pat, 300000, "write trunc");
        /* shrink to mid-block 100003 */
        LARGE_INTEGER li = { .QuadPart = 100003 };
        if (!SetFilePointerEx(h, li, NULL, FILE_BEGIN) || !SetEndOfFile(h)) die("shrink 100003");
        /* grow to 200000 */
        li.QuadPart = 200000;
        if (!SetFilePointerEx(h, li, NULL, FILE_BEGIN) || !SetEndOfFile(h)) die("grow 200000");
        pread_at(h, 0, got, 200000, "read after grow");
        if (memcmp(got, pat, 100003) != 0) { fprintf(stderr, "FAIL trunc prefix corrupted\n"); return 2; }
        for (int i = 100003; i < 200000; i++)
            if (got[i] != 0) { fprintf(stderr, "FAIL non-zero past old EOF at %d\n", i); return 2; }
        /* mapped section must refuse truncation */
        HANDLE mh = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL);
        if (!mh) die("CreateFileMapping");
        void* view = MapViewOfFile(mh, FILE_MAP_READ, 0, 0, 0);
        if (!view) die("MapViewOfFile");
        li.QuadPart = 50000;
        SetFilePointerEx(h, li, NULL, FILE_BEGIN);
        if (SetEndOfFile(h)) { fprintf(stderr, "FAIL truncated while user-mapped\n"); return 2; }
        UnmapViewOfFile(view);
        CloseHandle(mh);
        /* now shrink to 0, write 30 bytes, grow to 50000 */
        li.QuadPart = 0;
        if (!SetFilePointerEx(h, li, NULL, FILE_BEGIN) || !SetEndOfFile(h)) die("shrink 0");
        pwrite_at(h, 0, pat, 30, "write 30");
        li.QuadPart = 50000;
        if (!SetFilePointerEx(h, li, NULL, FILE_BEGIN) || !SetEndOfFile(h)) die("grow 50000");
        pread_at(h, 0, got, 50000, "read 50000");
        if (memcmp(got, pat, 30) != 0) { fprintf(stderr, "FAIL 30-byte prefix\n"); return 2; }
        for (int i = 30; i < 50000; i++)
            if (got[i] != 0) { fprintf(stderr, "FAIL non-zero at %d after grow from 30\n", i); return 2; }
        CloseHandle(h);
        free(pat);
        free(got);
        printf("FILES_TRUNC_OK\n");
        return 0;
    }

    if (!wcscmp(mode, L"frag")) {
        swprintf(p, 512, L"%ls\\winfrag.bin", dir);
        HANDLE h = CreateFileW(p, GENERIC_READ | GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, NULL);
        if (h == INVALID_HANDLE_VALUE) die("create winfrag.bin");
        uint8_t blk[4096], got[4096], zeros[4096] = { 0 };
        for (int i = 0; i < 1500; i++) {
            fill_pat(blk, 4096, 1000 + i);
            pwrite_at(h, (uint64_t)i * 8192, blk, 4096, "write frag");
        }
        FlushFileBuffers(h);
        for (int i = 0; i < 1500; i++) {
            fill_pat(blk, 4096, 1000 + i);
            pread_at(h, (uint64_t)i * 8192, got, 4096, "read frag data");
            if (memcmp(blk, got, 4096) != 0) { fprintf(stderr, "FAIL frag data %d\n", i); return 2; }
            if (i < 1499) {
                pread_at(h, (uint64_t)i * 8192 + 4096, got, 4096, "read frag hole");
                if (memcmp(zeros, got, 4096) != 0) { fprintf(stderr, "FAIL frag hole %d\n", i); return 2; }
            }
        }
        CloseHandle(h);
        printf("FILES_FRAG_OK\n");
        return 0;
    }

    /* data written into a hole and still in the cache is allocated for whoever asks */
    if (!wcscmp(mode, L"ranges")) {
        swprintf(p, 512, L"%ls\\ranges.bin", dir);
        HANDLE h = CreateFileW(p, GENERIC_READ | GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, NULL);
        if (h == INVALID_HANDLE_VALUE) die("create ranges.bin");
        FILE_END_OF_FILE_INFO eof = { .EndOfFile.QuadPart = 4 << 20 };
        if (!SetFileInformationByHandle(h, FileEndOfFileInfo, &eof, sizeof(eof))) die("growing ranges.bin");
        uint8_t* pat = malloc(65536);
        memset(pat, 0x5a, 65536);
        pwrite_at(h, 1 << 20, pat, 65536, "write ranges.bin");
        DWORD ret;
        FILE_ALLOCATED_RANGE_BUFFER q = { .FileOffset.QuadPart = 0, .Length.QuadPart = 4 << 20 }, r[8];
        if (!DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, &q, sizeof(q), r, sizeof(r), &ret, NULL))
            die("FSCTL_QUERY_ALLOCATED_RANGES");
        bool found = false;
        for (DWORD i = 0; i < ret / sizeof(r[0]); i++)
            if (r[i].FileOffset.QuadPart <= 1 << 20 && r[i].FileOffset.QuadPart + r[i].Length.QuadPart >= (1 << 20) + 65536)
                found = true;
        if (!found) {
            fprintf(stderr, "FAIL the data just written is a hole (%lu ranges)\n", ret / (DWORD)sizeof(r[0]));
            return 2;
        }
        CloseHandle(h);
        free(pat);
        printf("FILES_RANGES_OK\n");
        return 0;
    }

    if (!wcscmp(mode, L"big1k")) {
        swprintf(p, 512, L"%ls\\big4g.bin", dir);
        HANDLE h = CreateFileW(p, GENERIC_READ | GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, NULL);
        if (h == INVALID_HANDLE_VALUE) die("create big4g.bin");
        uint64_t off = (4ULL << 30) + (64ULL << 20);
        pwrite_at(h, 0, "HEAD4G", 6, "write big1k head");
        pwrite_at(h, off, "TAIL4G", 6, "write big1k tail");
        FlushFileBuffers(h);
        char b[16] = { 0 };
        pread_at(h, 0, b, 6, "read big1k head");
        if (memcmp(b, "HEAD4G", 6) != 0) { fprintf(stderr, "FAIL big1k head\n"); return 2; }
        pread_at(h, off, b, 6, "read big1k tail");
        if (memcmp(b, "TAIL4G", 6) != 0) { fprintf(stderr, "FAIL big1k tail\n"); return 2; }
        pread_at(h, 2ULL << 30, b, 16, "read big1k mid");
        for (int i = 0; i < 16; i++) if (b[i]) { fprintf(stderr, "FAIL big1k mid non-zero\n"); return 2; }
        CloseHandle(h);
        printf("FILES_BIG1K_OK\n");
        return 0;
    }

    if (!wcscmp(mode, L"16t")) {
        swprintf(p, 512, L"%ls\\max16t.bin", dir);
        HANDLE h = CreateFileW(p, GENERIC_READ | GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, NULL);
        if (h == INVALID_HANDLE_VALUE) die("create max16t.bin");
        DWORD ret = 0;
        DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &ret, NULL);
        uint64_t mid = 8ULL << 40;
        uint64_t tail = (1ULL << 44) - (64ULL << 10); /* 16 TiB - 64 KiB */
        pwrite_at(h, 0, "HEAD16T", 7, "write 16t head");
        pwrite_at(h, mid, "MID08TB", 7, "write 16t mid");
        pwrite_at(h, tail, "TAIL16T", 7, "write 16t tail");
        FlushFileBuffers(h);
        char b[16] = { 0 };
        pread_at(h, 0, b, 7, "read 16t head");
        if (memcmp(b, "HEAD16T", 7) != 0) { fprintf(stderr, "FAIL 16t head\n"); return 2; }
        pread_at(h, mid, b, 7, "read 16t mid");
        if (memcmp(b, "MID08TB", 7) != 0) { fprintf(stderr, "FAIL 16t mid\n"); return 2; }
        pread_at(h, tail, b, 7, "read 16t tail");
        if (memcmp(b, "TAIL16T", 7) != 0) { fprintf(stderr, "FAIL 16t tail\n"); return 2; }
        CloseHandle(h);
        printf("FILES_16T_OK\n");
        return 0;
    }

    fprintf(stderr, "unknown files mode %ls\n", mode);
    return 1;
}

/* ------------------------------------------------------------------------
 * links: E6 write round-trip (hard links, relative/drive/LX/slow symlinks)
 * ------------------------------------------------------------------------ */
static int cmd_links(const wchar_t* dir) {
    wchar_t p1[512], p2[512], p3[512];

    swprintf(p1, 512, L"%ls\\base.txt", dir);
    swprintf(p2, 512, L"%ls\\hard1.txt", dir);
    swprintf(p3, 512, L"%ls\\base_renamed.txt", dir);
    write_file_str(p1, "base-content", 0);
    if (!CreateHardLinkW(p2, p1, NULL)) die("CreateHardLinkW");

    BY_HANDLE_FILE_INFORMATION i1, i2;
    HANDLE h1 = CreateFileW(p1, FILE_READ_ATTRIBUTES, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING, 0, NULL);
    HANDLE h2 = CreateFileW(p2, FILE_READ_ATTRIBUTES, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING, 0, NULL);
    if (h1 == INVALID_HANDLE_VALUE || h2 == INVALID_HANDLE_VALUE) die("open hard links");
    GetFileInformationByHandle(h1, &i1);
    GetFileInformationByHandle(h2, &i2);
    CloseHandle(h1);
    CloseHandle(h2);
    if (i1.nFileIndexLow != i2.nFileIndexLow || i1.nFileIndexHigh != i2.nFileIndexHigh || i1.nNumberOfLinks != 2) {
        fprintf(stderr, "FAIL hard link info mismatch links=%lu\n", (unsigned long)i1.nNumberOfLinks);
        return 2;
    }
    if (!MoveFileW(p1, p3)) die("rename hard link");
    check_file_str(p2, "base-content", 0);
    if (!DeleteFileW(p3)) die("delete renamed link");
    h2 = CreateFileW(p2, FILE_READ_ATTRIBUTES, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
    GetFileInformationByHandle(h2, &i2);
    CloseHandle(h2);
    if (i2.nNumberOfLinks != 1) {
        fprintf(stderr, "FAIL links after delete=%lu want 1\n", (unsigned long)i2.nNumberOfLinks);
        return 2;
    }
    check_file_str(p2, "base-content", 0);

    /* relative symlink */
    swprintf(p1, 512, L"%ls\\sym_rel", dir);
    if (!CreateSymbolicLinkW(p1, L"hard1.txt", 0)) die("CreateSymbolicLinkW rel");
    check_file_str(p1, "base-content", 0);

    /* drive-letter absolute symlink -> /mnt/c/Windows/win.ini */
    swprintf(p1, 512, L"%ls\\sym_drv", dir);
    if (!CreateSymbolicLinkW(p1, L"C:\\Windows\\win.ini", 0)) die("CreateSymbolicLinkW drv");

    /* slow symlink (> 60 bytes) */
    wchar_t long_target[200];
    wcscpy(long_target, L"a\\b\\c\\d\\e\\f\\g\\h\\i\\j\\k\\l\\m\\n\\o\\p\\q\\r\\s\\t\\u\\v\\w\\x\\y\\z\\long_target_name_beyond_60_bytes.txt");
    swprintf(p1, 512, L"%ls\\sym_slow", dir);
    if (!CreateSymbolicLinkW(p1, long_target, 0)) die("CreateSymbolicLinkW slow");

    /* LX symlink via FSCTL_SET_REPARSE_POINT */
    swprintf(p1, 512, L"%ls\\sym_lx", dir);
    HANDLE hlx = CreateFileW(p1, GENERIC_READ | GENERIC_WRITE, 0, NULL, CREATE_ALWAYS,
                             FILE_FLAG_OPEN_REPARSE_POINT, NULL);
    if (hlx == INVALID_HANDLE_VALUE) die("create sym_lx");
    const char* lx_target = "/usr/local/bin/example";
    size_t tlen = strlen(lx_target);
    uint8_t rp[128] = { 0 };
    *(ULONG*)(rp + 0) = 0xA000001D; /* IO_REPARSE_TAG_LX_SYMLINK */
    *(USHORT*)(rp + 4) = (USHORT)(4 + tlen);
    *(ULONG*)(rp + 8) = 2; /* version 2 */
    memcpy(rp + 12, lx_target, tlen);
    DWORD ret = 0;
    if (!DeviceIoControl(hlx, FSCTL_SET_REPARSE_POINT, rp, (DWORD)(12 + tlen), NULL, 0, &ret, NULL))
        die("FSCTL_SET_REPARSE_POINT LX");
    CloseHandle(hlx);

    printf("LINKS_OK\n");
    return 0;
}

/* ------------------------------------------------------------------------
 * xattrs: E7 user.* EAs, large ea_inode, shared block COW, $LX*
 * ------------------------------------------------------------------------ */
typedef struct {
    ULONG NextEntryOffset;
    UCHAR Flags, EaNameLength;
    USHORT EaValueLength;
    CHAR EaName[1];
} my_full_ea;

typedef struct {
    ULONG NextEntryOffset;
    UCHAR EaNameLength;
    CHAR EaName[1];
} my_get_ea;

static void set_one_ea(HANDLE h, const char* name, const void* val, USHORT vlen) {
    size_t nlen = strlen(name);
    size_t sz = FIELD_OFFSET(my_full_ea, EaName) + nlen + 1 + vlen;
    my_full_ea* e = calloc(1, sz);
    e->EaNameLength = (UCHAR)nlen;
    e->EaValueLength = vlen;
    memcpy(e->EaName, name, nlen + 1);
    if (vlen) memcpy(e->EaName + nlen + 1, val, vlen);
    IO_STATUS_BLOCK iosb;
    NTSTATUS st = pNtSetEa(h, &iosb, e, (ULONG)sz);
    free(e);
    if (st < 0) die_nt("NtSetEaFile", st);
}

static int get_one_ea(HANDLE h, const char* name, uint8_t* out, size_t cap) {
    size_t nlen = strlen(name);
    size_t gsz = FIELD_OFFSET(my_get_ea, EaName) + nlen + 1;
    my_get_ea* g = calloc(1, gsz);
    g->EaNameLength = (UCHAR)nlen;
    memcpy(g->EaName, name, nlen + 1);
    size_t osz = FIELD_OFFSET(my_full_ea, EaName) + nlen + 1 + cap + 16;
    uint8_t* obuf = calloc(1, osz);
    IO_STATUS_BLOCK iosb;
    NTSTATUS st = pNtQueryEa(h, &iosb, obuf, (ULONG)osz, TRUE, g, (ULONG)gsz, NULL, TRUE);
    free(g);
    if (st < 0) {
        free(obuf);
        die_nt("NtQueryEaFile", st);
    }
    my_full_ea* e = (my_full_ea*)obuf;
    int vlen = e->EaValueLength;
    if (vlen && (size_t)vlen <= cap)
        memcpy(out, e->EaName + e->EaNameLength + 1, vlen);
    free(obuf);
    return vlen;
}

static int cmd_xattrs(const wchar_t* dir, bool big) {
    init_nt();
    wchar_t p[512];
    swprintf(p, 512, L"%ls\\ea_file.txt", dir);
    HANDLE h = CreateFileW(p, GENERIC_READ | GENERIC_WRITE | FILE_READ_EA | FILE_WRITE_EA, 0, NULL, CREATE_ALWAYS, 0, NULL);
    if (h == INVALID_HANDLE_VALUE) die("create ea_file.txt");

    uint8_t med[300], got[65536];
    fill_pat(med, sizeof(med), 55);
    set_one_ea(h, "alpha", "hello", 5);
    set_one_ea(h, "beta", med, sizeof(med));

    int l = get_one_ea(h, "alpha", got, sizeof(got));
    if (l != 5 || memcmp(got, "hello", 5) != 0) { fprintf(stderr, "FAIL ea alpha\n"); return 2; }
    l = get_one_ea(h, "beta", got, sizeof(got));
    if (l != sizeof(med) || memcmp(got, med, sizeof(med)) != 0) { fprintf(stderr, "FAIL ea beta\n"); return 2; }

    /* update alpha, delete beta */
    set_one_ea(h, "alpha", "world!", 6);
    set_one_ea(h, "beta", NULL, 0);
    l = get_one_ea(h, "alpha", got, sizeof(got));
    if (l != 6 || memcmp(got, "world!", 6) != 0) { fprintf(stderr, "FAIL ea alpha updated\n"); return 2; }
    l = get_one_ea(h, "beta", got, sizeof(got));
    if (l != 0) { fprintf(stderr, "FAIL ea beta not deleted (len=%d)\n", l); return 2; }

    if (big) {
        uint8_t* bigv = malloc(48000);
        fill_pat(bigv, 48000, 99);
        set_one_ea(h, "largeval", bigv, 48000);
        l = get_one_ea(h, "largeval", got, sizeof(got));
        if (l != 48000 || memcmp(got, bigv, 48000) != 0) {
            fprintf(stderr, "FAIL ea largeval len=%d\n", l);
            return 2;
        }
        free(bigv);
    }

    /* $LXUID, $LXGID, $LXMOD */
    ULONG uid = 1234, gid = 5678, mode = 0100751;
    set_one_ea(h, "$LXUID", &uid, 4);
    set_one_ea(h, "$LXGID", &gid, 4);
    set_one_ea(h, "$LXMOD", &mode, 4);
    ULONG gu = 0, gg = 0, gm = 0;
    if (get_one_ea(h, "$LXUID", (uint8_t*)&gu, 4) != 4 || gu != 1234) { fprintf(stderr, "FAIL $LXUID %lu\n", gu); return 2; }
    if (get_one_ea(h, "$LXGID", (uint8_t*)&gg, 4) != 4 || gg != 5678) { fprintf(stderr, "FAIL $LXGID %lu\n", gg); return 2; }
    if (get_one_ea(h, "$LXMOD", (uint8_t*)&gm, 4) != 4 || (gm & 07777) != 0751) { fprintf(stderr, "FAIL $LXMOD %lo\n", gm); return 2; }
    CloseHandle(h);

    /* shared xattr block COW test if shared1/shared2 exist */
    swprintf(p, 512, L"%ls\\shared1", dir);
    if (GetFileAttributesW(p) != INVALID_FILE_ATTRIBUTES) {
        HANDLE s1 = CreateFileW(p, FILE_READ_EA | FILE_WRITE_EA, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
        if (s1 == INVALID_HANDLE_VALUE) die("open shared1");
        set_one_ea(s1, "cow", "modified", 8);
        CloseHandle(s1);
        swprintf(p, 512, L"%ls\\shared2", dir);
        HANDLE s2 = CreateFileW(p, FILE_READ_EA, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
        if (s2 == INVALID_HANDLE_VALUE) die("open shared2");
        if (get_one_ea(s2, "cow", got, sizeof(got)) != 0) {
            fprintf(stderr, "FAIL shared xattr block leaked change to shared2!\n");
            return 2;
        }
        CloseHandle(s2);
    }

    printf("XATTRS_OK\n");
    return 0;
}

/* ------------------------------------------------------------------------
 * orphans: E9 deleting open files (delete-on-close & POSIX delete)
 * ------------------------------------------------------------------------ */
static int cmd_orphans(const wchar_t* dir) {
    init_nt();
    wchar_t p[512];
    const DWORD sz = 1 << 20;
    uint8_t* pat = malloc(sz);
    uint8_t* got = malloc(sz);
    fill_pat(pat, sz, 333);

    /* 1. Standard delete-on-close while held open */
    swprintf(p, 512, L"%ls\\doc.bin", dir);
    HANDLE h1 = CreateFileW(p, GENERIC_READ | GENERIC_WRITE | DELETE,
                            FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, CREATE_ALWAYS, 0, NULL);
    HANDLE h2 = CreateFileW(p, GENERIC_READ | GENERIC_WRITE,
                            FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING, 0, NULL);
    if (h1 == INVALID_HANDLE_VALUE || h2 == INVALID_HANDLE_VALUE) die("open doc.bin");
    pwrite_at(h1, 0, pat, sz, "write doc.bin");
    FILE_DISPOSITION_INFO di = { .DeleteFile = TRUE };
    if (!SetFileInformationByHandle(h1, FileDispositionInfo, &di, sizeof(di))) die("set disp doc");
    CloseHandle(h1);
    /* new opens must see DELETE_PENDING (ACCESS_DENIED in Win32) */
    HANDLE h3 = CreateFileW(p, GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING, 0, NULL);
    if (h3 != INVALID_HANDLE_VALUE) { CloseHandle(h3); fprintf(stderr, "FAIL opened delete-pending file\n"); return 2; }
    pread_at(h2, 0, got, sz, "read doc.bin while pending");
    if (memcmp(pat, got, sz) != 0) { fprintf(stderr, "FAIL doc.bin content\n"); return 2; }
    CloseHandle(h2);
    if (GetFileAttributesW(p) != INVALID_FILE_ATTRIBUTES) { fprintf(stderr, "FAIL doc.bin still exists\n"); return 2; }

    /* 2. POSIX delete while held open */
    swprintf(p, 512, L"%ls\\posix.bin", dir);
    h1 = CreateFileW(p, GENERIC_READ | GENERIC_WRITE | DELETE,
                     FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, CREATE_ALWAYS, 0, NULL);
    h2 = CreateFileW(p, GENERIC_READ | GENERIC_WRITE,
                     FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING, 0, NULL);
    if (h1 == INVALID_HANDLE_VALUE || h2 == INVALID_HANDLE_VALUE) die("open posix.bin");
    pwrite_at(h1, 0, pat, sz, "write posix.bin");
    struct { ULONG Flags; } dix = { 0x01 /* DELETE */ | 0x02 /* POSIX_SEMANTICS */ };
    IO_STATUS_BLOCK iosb;
    NTSTATUS st = pNtSetInfo(h1, &iosb, &dix, sizeof(dix), 64 /* FileDispositionInformationEx */);
    if (st < 0) die_nt("FileDispositionInformationEx POSIX", st);
    CloseHandle(h1);
    /* name must be immediately reusable */
    write_file_str(p, "replacement", 0);
    /* original open handle still reads original 1 MiB */
    pread_at(h2, 0, got, sz, "read unlinked posix.bin");
    if (memcmp(pat, got, sz) != 0) { fprintf(stderr, "FAIL unlinked posix.bin content\n"); return 2; }
    CloseHandle(h2);
    check_file_str(p, "replacement", 0);

    free(pat);
    free(got);
    printf("ORPHANS_OK\n");
    return 0;
}

static int cmd_holdunlink(const wchar_t* path) {
    init_nt();
    const DWORD sz = 2 << 20;
    uint8_t* pat = malloc(sz);
    fill_pat(pat, sz, 444);
    HANDLE h1 = CreateFileW(path, GENERIC_READ | GENERIC_WRITE | DELETE,
                            FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, CREATE_ALWAYS, 0, NULL);
    HANDLE h2 = CreateFileW(path, GENERIC_READ | GENERIC_WRITE,
                            FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING, 0, NULL);
    if (h1 == INVALID_HANDLE_VALUE || h2 == INVALID_HANDLE_VALUE) die("holdunlink open");
    pwrite_at(h1, 0, pat, sz, "holdunlink write");
    FlushFileBuffers(h1);
    struct { ULONG Flags; } dix = { 0x01 | 0x02 };
    IO_STATUS_BLOCK iosb;
    NTSTATUS st = pNtSetInfo(h1, &iosb, &dix, sizeof(dix), 64);
    if (st < 0) die_nt("holdunlink posix", st);
    CloseHandle(h1);
    FlushFileBuffers(h2);
    printf("HOLD_READY\n");
    fflush(stdout);
    Sleep(600000);
    CloseHandle(h2);
    free(pat);
    return 0;
}

/* ------------------------------------------------------------------------
 * times: E10 pre-1970, post-2038, 2445, nanoseconds, crtime
 * ------------------------------------------------------------------------ */
typedef struct {
    LARGE_INTEGER CreationTime, LastAccessTime, LastWriteTime, ChangeTime;
    ULONG FileAttributes;
} my_basic_info;

static LONGLONG to_nt(int64_t unix_sec, uint32_t nsec) {
    return (unix_sec + 11644473600LL) * 10000000LL + nsec / 100;
}

static int cmd_times(const wchar_t* dir) {
    init_nt();
    struct {
        const wchar_t* name;
        int64_t mtime; uint32_t mnsec;
        int64_t crtime; uint32_t crnsec;
    } cases[] = {
        { L"t_pre1970", -616896000LL, 123456700, -1000000000LL, 987654300 }, /* 1950 & 1938 */
        { L"t_1902",    -2140000000LL, 500000000, -2100000000LL, 100000000 }, /* 1902 */
        { L"t_2050",    2524608000LL, 111222300, 2500000000LL, 444555600 },   /* 2050 */
        { L"t_2106",    4300000000LL, 777888900, 4294967296LL, 200 },         /* post-2^32 */
        { L"t_2445",    15000000000LL, 999999900, 14900000000LL, 100 },       /* year ~2445 */
    };
    wchar_t p[512];
    for (size_t i = 0; i < sizeof(cases) / sizeof(cases[0]); i++) {
        swprintf(p, 512, L"%ls\\%ls", dir, cases[i].name);
        HANDLE h = CreateFileW(p, GENERIC_READ | GENERIC_WRITE | FILE_WRITE_ATTRIBUTES, 0, NULL, CREATE_ALWAYS, 0, NULL);
        if (h == INVALID_HANDLE_VALUE) die("create time file");
        my_basic_info bi = { 0 }, got = { 0 };
        bi.CreationTime.QuadPart = to_nt(cases[i].crtime, cases[i].crnsec);
        bi.LastWriteTime.QuadPart = to_nt(cases[i].mtime, cases[i].mnsec);
        bi.LastAccessTime.QuadPart = to_nt(cases[i].mtime, cases[i].mnsec);
        IO_STATUS_BLOCK iosb;
        NTSTATUS st = pNtSetInfo(h, &iosb, &bi, sizeof(bi), 4 /* FileBasicInformation */);
        if (st < 0) die_nt("set FileBasicInformation", st);
        st = pNtQueryInfo(h, &iosb, &got, sizeof(got), 4);
        if (st < 0) die_nt("query FileBasicInformation", st);
        CloseHandle(h);
        if (got.LastWriteTime.QuadPart != bi.LastWriteTime.QuadPart) {
            fprintf(stderr, "FAIL %ls mtime got=%lld want=%lld\n", cases[i].name,
                    got.LastWriteTime.QuadPart, bi.LastWriteTime.QuadPart);
            return 2;
        }
        printf("TIME %ls mtime=%lld crtime=%lld\n", cases[i].name, got.LastWriteTime.QuadPart, got.CreationTime.QuadPart);
    }
    printf("TIMES_OK\n");
    return 0;
}

/* ------------------------------------------------------------------------
 * casefold: E12 casefold lookups, collisions, FileCaseSensitiveInformation
 * ------------------------------------------------------------------------ */
static int cmd_casefold(const wchar_t* root) {
    init_nt();
    wchar_t p[512], p2[512];

    /* 1. Existing +F dir "cf": lookup mixed case & Unicode */
    swprintf(p, 512, L"%ls\\cf\\hello.txt", root);
    check_file_str(p, "hi", FILE_FLAG_POSIX_SEMANTICS);
    swprintf(p, 512, L"%ls\\cf\\strasse", root);
    check_file_str(p, "s", FILE_FLAG_POSIX_SEMANTICS);
    swprintf(p, 512, L"%ls\\cf\\école", root);
    check_file_str(p, "e", FILE_FLAG_POSIX_SEMANTICS);

    /* creating a case-colliding file in +F dir must fail with ERROR_FILE_EXISTS */
    swprintf(p, 512, L"%ls\\cf\\HELLO.TXT", root);
    HANDLE dup = CreateFileW(p, GENERIC_WRITE, 0, NULL, CREATE_NEW, FILE_FLAG_POSIX_SEMANTICS, NULL);
    if (dup != INVALID_HANDLE_VALUE) {
        CloseHandle(dup);
        fprintf(stderr, "FAIL casefold allowed duplicate HELLO.TXT\n");
        return 2;
    }

    /* 2. Query FileCaseSensitiveInformation on cf (0) vs new normal dir (1) */
    swprintf(p, 512, L"%ls\\cf", root);
    HANDLE hd = CreateFileW(p, FILE_READ_ATTRIBUTES, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING,
                            FILE_FLAG_BACKUP_SEMANTICS, NULL);
    if (hd == INVALID_HANDLE_VALUE) die("open cf");
    ULONG cs = 99;
    IO_STATUS_BLOCK iosb;
    NTSTATUS st = pNtQueryInfo(hd, &iosb, &cs, sizeof(cs), 71 /* FileCaseSensitiveInformation */);
    CloseHandle(hd);
    if (st < 0 || cs != 0) {
        fprintf(stderr, "FAIL cf FileCaseSensitiveInformation st=%08lx cs=%lu (want 0)\n", (unsigned long)st, cs);
        return 2;
    }

    /* 3. Create new dir, set it to case-insensitive (+F), create & test */
    swprintf(p, 512, L"%ls\\win_cf", root);
    if (!CreateDirectoryW(p, NULL)) die("CreateDirectory win_cf");
    hd = CreateFileW(p, FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES | DELETE,
                     FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, NULL);
    if (hd == INVALID_HANDLE_VALUE) die("open win_cf");
    st = pNtQueryInfo(hd, &iosb, &cs, sizeof(cs), 71);
    if (st < 0 || cs != 1) { fprintf(stderr, "FAIL win_cf initial cs=%lu want 1\n", cs); return 2; }
    cs = 0; /* make case-insensitive (+F) */
    st = pNtSetInfo(hd, &iosb, &cs, sizeof(cs), 71);
    if (st < 0) die_nt("set win_cf case-insensitive", st);
    st = pNtQueryInfo(hd, &iosb, &cs, sizeof(cs), 71);
    if (st < 0 || cs != 0) { fprintf(stderr, "FAIL win_cf after set cs=%lu want 0\n", cs); return 2; }
    /* write a file inside, then verify toggling back fails with DIRECTORY_NOT_EMPTY */
    swprintf(p2, 512, L"%ls\\win_cf\\FooBar.txt", root);
    write_file_str(p2, "cfdata", FILE_FLAG_POSIX_SEMANTICS);
    swprintf(p2, 512, L"%ls\\win_cf\\foobar.txt", root);
    check_file_str(p2, "cfdata", FILE_FLAG_POSIX_SEMANTICS);
    cs = 1;
    st = pNtSetInfo(hd, &iosb, &cs, sizeof(cs), 71);
    CloseHandle(hd);
    if (st >= 0) { fprintf(stderr, "FAIL toggled casefold on non-empty dir\n"); return 2; }

    printf("CASEFOLD_OK\n");
    return 0;
}

/* ------------------------------------------------------------------------
 * storm: E8 metadata storm with durable ack log
 * ------------------------------------------------------------------------ */
static int cmd_storm(const wchar_t* dir, const wchar_t* ackpath, uint64_t seed, int seconds) {
    init_nt();
    CreateDirectoryW(dir, NULL);
    HANDLE ack = CreateFileW(ackpath, GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS,
                             FILE_FLAG_WRITE_THROUGH, NULL);
    if (ack == INVALID_HANDLE_VALUE) die("create storm acklog");

    uint64_t x = seed * 0x9E3779B97F4A7C15ULL + 1;
    ULONGLONG end = GetTickCount64() + (ULONGLONG)seconds * 1000ULL;
    int seq = 0;
    wchar_t p1[512], p2[512];
    char line[256];

    while (GetTickCount64() < end) {
        x ^= x >> 12; x ^= x << 25; x ^= x >> 27;
        uint64_t r = x * 0x2545F4914F6CDD1DULL;
        int op = (int)(r % 5);
        int k = seq++;

        if (op == 0 || k < 10) {
            /* create + write + flush */
            swprintf(p1, 512, L"%ls\\f_%d", dir, k);
            HANDLE h = CreateFileW(p1, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);
            if (h == INVALID_HANDLE_VALUE) die("storm create");
            char body[64];
            int blen = snprintf(body, sizeof(body), "body-%d", k);
            DWORD w = 0;
            if (!WriteFile(h, body, blen, &w, NULL) || w != (DWORD)blen) die("storm write");
            if (!FlushFileBuffers(h)) die("storm flush");
            CloseHandle(h);
            int n = snprintf(line, sizeof(line), "CREATE f_%d body-%d\n", k, k);
            WriteFile(ack, line, n, &w, NULL);
            FlushFileBuffers(ack);
        } else if (op == 1) {
            /* mkdir + file inside + flush */
            swprintf(p1, 512, L"%ls\\d_%d", dir, k);
            if (!CreateDirectoryW(p1, NULL)) die("storm mkdir");
            swprintf(p2, 512, L"%ls\\d_%d\\in", dir, k);
            HANDLE h = CreateFileW(p2, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);
            if (h == INVALID_HANDLE_VALUE) die("storm mkdir file");
            DWORD w = 0;
            WriteFile(h, "in", 2, &w, NULL);
            if (!FlushFileBuffers(h)) die("storm mkdir flush");
            CloseHandle(h);
            int n = snprintf(line, sizeof(line), "CREATE d_%d/in in\n", k);
            WriteFile(ack, line, n, &w, NULL);
            FlushFileBuffers(ack);
        } else if (op == 2) {
            /* create + hardlink + flush */
            swprintf(p1, 512, L"%ls\\hl_a_%d", dir, k);
            swprintf(p2, 512, L"%ls\\hl_b_%d", dir, k);
            HANDLE h = CreateFileW(p1, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);
            if (h == INVALID_HANDLE_VALUE) die("storm hl create");
            DWORD w = 0;
            WriteFile(h, "hl", 2, &w, NULL);
            CloseHandle(h);
            if (!CreateHardLinkW(p2, p1, NULL)) die("storm hardlink");
            HANDLE hd = CreateFileW(dir, GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING,
                                    FILE_FLAG_BACKUP_SEMANTICS, NULL);
            if (hd != INVALID_HANDLE_VALUE) { FlushFileBuffers(hd); CloseHandle(hd); }
            int n = snprintf(line, sizeof(line), "CREATE hl_a_%d hl\nCREATE hl_b_%d hl\n", k, k);
            WriteFile(ack, line, n, &w, NULL);
            FlushFileBuffers(ack);
        } else if (op == 3) {
            /* create + rename + flush */
            swprintf(p1, 512, L"%ls\\tmp_%d", dir, k);
            swprintf(p2, 512, L"%ls\\ren_%d", dir, k);
            HANDLE h = CreateFileW(p1, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);
            if (h == INVALID_HANDLE_VALUE) die("storm ren create");
            DWORD w = 0;
            WriteFile(h, "rn", 2, &w, NULL);
            FlushFileBuffers(h);
            CloseHandle(h);
            if (!MoveFileExW(p1, p2, MOVEFILE_REPLACE_EXISTING)) die("storm rename");
            HANDLE hd = CreateFileW(dir, GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING,
                                    FILE_FLAG_BACKUP_SEMANTICS, NULL);
            if (hd != INVALID_HANDLE_VALUE) { FlushFileBuffers(hd); CloseHandle(hd); }
            int n = snprintf(line, sizeof(line), "CREATE ren_%d rn\n", k);
            WriteFile(ack, line, n, &w, NULL);
            FlushFileBuffers(ack);
        } else {
            /* create + set EA + flush */
            swprintf(p1, 512, L"%ls\\ea_%d", dir, k);
            HANDLE h = CreateFileW(p1, GENERIC_READ | GENERIC_WRITE | FILE_WRITE_EA, 0, NULL, CREATE_ALWAYS, 0, NULL);
            if (h == INVALID_HANDLE_VALUE) die("storm ea create");
            DWORD w = 0;
            WriteFile(h, "ea", 2, &w, NULL);
            set_one_ea(h, "tag", "val", 3);
            if (!FlushFileBuffers(h)) die("storm ea flush");
            CloseHandle(h);
            int n = snprintf(line, sizeof(line), "CREATE ea_%d ea\n", k);
            WriteFile(ack, line, n, &w, NULL);
            FlushFileBuffers(ack);
        }
    }
    CloseHandle(ack);
    printf("STORM_OK ops=%d\n", seq);
    return 0;
}

/* ------------------------------------------------------------------------
 * large: E13 >16 TiB volume check
 * ------------------------------------------------------------------------ */
static int cmd_large(const wchar_t* root) {
    ULARGE_INTEGER avail, total, freeb;
    if (!GetDiskFreeSpaceExW(root, &avail, &total, &freeb))
        die("GetDiskFreeSpaceExW");
    uint64_t tb16 = 16ULL << 40;
    if (total.QuadPart <= tb16) {
        fprintf(stderr, "FAIL volume size %llu <= 16 TiB\n", (unsigned long long)total.QuadPart);
        return 2;
    }
    wchar_t p[512];
    swprintf(p, 512, L"%ls\\win_large.bin", root);
    uint8_t* pat = malloc(1 << 20);
    uint8_t* got = malloc(1 << 20);
    fill_pat(pat, 1 << 20, 1313);
    HANDLE h = CreateFileW(p, GENERIC_READ | GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);
    if (h == INVALID_HANDLE_VALUE) die("create win_large.bin");
    pwrite_at(h, 0, pat, 1 << 20, "write win_large.bin");
    FlushFileBuffers(h);
    pread_at(h, 0, got, 1 << 20, "read win_large.bin");
    if (memcmp(pat, got, 1 << 20) != 0) { fprintf(stderr, "FAIL win_large.bin mismatch\n"); return 2; }
    CloseHandle(h);
    free(pat);
    free(got);
    printf("LARGE_OK total=%llu free=%llu\n", (unsigned long long)total.QuadPart, (unsigned long long)freeb.QuadPart);
    return 0;
}

static int cmd_offline(const wchar_t* letter, int disknum) {
    wchar_t dev[16];
    swprintf(dev, 16, L"\\\\.\\%lc:", letter[0]);
    HANDLE h = CreateFileW(dev, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL,
                           OPEN_EXISTING, 0, NULL);
    if (h == INVALID_HANDLE_VALUE) die("open volume for offline");
    DWORD ret = 0;
    for (int i = 0; i < 10; i++) {
        if (DeviceIoControl(h, FSCTL_LOCK_VOLUME, NULL, 0, NULL, 0, &ret, NULL))
            break;
        Sleep(500);
    }
    if (!DeviceIoControl(h, FSCTL_DISMOUNT_VOLUME, NULL, 0, NULL, 0, &ret, NULL))
        die("FSCTL_DISMOUNT_VOLUME");
    /* Hold the locked/dismounted handle open while offlining the disk so nothing remounts it */
    wchar_t cmd[256];
    swprintf(cmd, 256, L"powershell.exe -NoProfile -Command \"Set-Disk -Number %d -IsOffline $true\"", disknum);
    STARTUPINFOW si = { .cb = sizeof(si) };
    PROCESS_INFORMATION pi = { 0 };
    if (!CreateProcessW(NULL, cmd, NULL, NULL, FALSE, 0, NULL, NULL, &si, &pi))
        die("CreateProcess Set-Disk");
    WaitForSingleObject(pi.hProcess, 60000);
    DWORD ec = 1;
    GetExitCodeProcess(pi.hProcess, &ec);
    CloseHandle(pi.hProcess);
    CloseHandle(pi.hThread);
    CloseHandle(h);
    if (ec != 0) {
        fprintf(stderr, "FAIL Set-Disk offline exit=%lu\n", (unsigned long)ec);
        return 2;
    }
    printf("OFFLINE_OK\n");
    return 0;
}

/* rawwrite: what a formatter does: locks the volume, overwrites its start, dismounts it (or
 * just closes it) */
static int cmd_rawwrite(const wchar_t* letter, bool dismount) {
    const DWORD sz = 1 << 20;
    wchar_t dev[16];
    uint8_t *buf, *got;
    DWORD ret = 0;
    bool locked = false;

    swprintf(dev, 16, L"\\\\.\\%lc:", letter[0]);
    buf = VirtualAlloc(NULL, sz, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    got = VirtualAlloc(NULL, sz, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (!buf || !got)
        die("VirtualAlloc");
    memset(buf, 0x5A, sz);
    HANDLE h = CreateFileW(dev, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL,
                           OPEN_EXISTING, 0, NULL);
    if (h == INVALID_HANDLE_VALUE)
        die("open volume");
    for (int i = 0; i < 20 && !locked; i++) {
        locked = DeviceIoControl(h, FSCTL_LOCK_VOLUME, NULL, 0, NULL, 0, &ret, NULL);
        if (!locked)
            Sleep(500);
    }
    if (!locked)
        die("FSCTL_LOCK_VOLUME");
    Sleep(2000);
    pwrite_at(h, 0, buf, sz, "write to the volume");
    Sleep(3000);    /* (a commit's time) */
    pread_at(h, 0, got, sz, "read from the volume");
    if (memcmp(buf, got, sz)) {
        fprintf(stderr, "FAIL the volume changed under the lock\n");
        return 2;
    }
    if (dismount && !DeviceIoControl(h, FSCTL_DISMOUNT_VOLUME, NULL, 0, NULL, 0, &ret, NULL))
        die("FSCTL_DISMOUNT_VOLUME");
    CloseHandle(h);
    Sleep(2000);
    printf("RAW_OK\n");
    return 0;
}

int wmain(int argc, wchar_t** argv) {
    if (argc >= 4 && !wcscmp(argv[1], L"offline"))
        return cmd_offline(argv[2], _wtoi(argv[3]));
    if (argc >= 3 && !wcscmp(argv[1], L"names"))
        return cmd_names(argv[2]);
    if (argc >= 4 && !wcscmp(argv[1], L"dirs"))
        return cmd_dirs(argv[2], _wtoi(argv[3]), argc >= 5 && !wcscmp(argv[4], L"long"));
    if (argc >= 4 && !wcscmp(argv[1], L"files"))
        return cmd_files(argv[2], argv[3]);
    if (argc >= 3 && !wcscmp(argv[1], L"links"))
        return cmd_links(argv[2]);
    if (argc >= 3 && !wcscmp(argv[1], L"xattrs"))
        return cmd_xattrs(argv[2], argc >= 4 && !wcscmp(argv[3], L"big"));
    if (argc >= 3 && !wcscmp(argv[1], L"orphans"))
        return cmd_orphans(argv[2]);
    if (argc >= 3 && !wcscmp(argv[1], L"holdunlink"))
        return cmd_holdunlink(argv[2]);
    if (argc >= 3 && !wcscmp(argv[1], L"times"))
        return cmd_times(argv[2]);
    if (argc >= 3 && !wcscmp(argv[1], L"casefold"))
        return cmd_casefold(argv[2]);
    if (argc >= 6 && !wcscmp(argv[1], L"storm"))
        return cmd_storm(argv[2], argv[3], _wcstoui64(argv[4], NULL, 10), _wtoi(argv[5]));
    if (argc >= 3 && !wcscmp(argv[1], L"large"))
        return cmd_large(argv[2]);
    if (argc >= 3 && !wcscmp(argv[1], L"rawwrite"))
        return cmd_rawwrite(argv[2], argc >= 4 && !wcscmp(argv[3], L"dismount"));
    fprintf(stderr, "usage: e4test names|dirs|files|links|xattrs|orphans|holdunlink|times|casefold|storm|large|rawwrite ...\n");
    return 1;
}
