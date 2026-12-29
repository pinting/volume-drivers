#!/bin/bash
# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Downloads the third-party filesystem test suites used by F15 to build/fstests. None of these are part of
# volume-drivers. The downloads are checked against known hashes.
#
#   winfsp-tests   WinFsp's test suite from the WinFsp 2.2 release (GPLv3), used in external mode, which tests
#                  the filesystem of the current directory. It's linked with winfsp-x64.dll, which we extract
#                  from the WinFsp installer. The WinFsp driver isn't needed.
#   winfstest      Win32 filesystem tests from billziss-gh/secfs.test (BSD-style licence), built using
#                  MinGW-w64. The scripts are for Python 2, so tests/cmd/srcpatch converts them to Python 3.
#                  They're run using the embeddable Python for Windows.
#   fsx            Windows port of Apple's fsx from the same repository (APSL 2.0), as used by WinFsp's CI,
#                  built using MinGW-w64.
#
# This needs curl, msitools (msiextract), 7z, go and x86_64-w64-mingw32-gcc.
set -euo pipefail

cd "$(dirname "$0")/../.."
. tests/thirdparty/pinned.sh

out=build/fstests
downloads=$out/dl
sources=$out/src
unpacked=$out/x
compiler=x86_64-w64-mingw32-gcc

fetch_archives() {
    local winfsp=https://github.com/winfsp/winfsp/releases/download/v2.2
    local secfs=https://codeload.github.com/billziss-gh/secfs.test/tar.gz/edf5eb4a108bfb41073f765aef0cdd32bb3ee1ed
    local python=https://www.python.org/ftp/python/3.13.9/python-3.13.9-embed-amd64.zip

    mkdir -p "$downloads"
    fetch "$winfsp/winfsp-tests-2.2.26323.zip" "$downloads/winfsp-tests.zip" \
        17bdae984b2683f9a6e37d3b2d394c7fbd71cb9295c4b450370641648a8a0276
    fetch "$winfsp/winfsp-2.2.26323.msi" "$downloads/winfsp.msi" \
        36ce01f9eedbbe6842b7fb4bedc79d7d4f71983e8aceb6877b46a07b331c7e19
    fetch "$secfs" "$downloads/secfs.tar.gz" b733bf40549631cfe568083f5ed2e3ab83362c2f4f53e07549ad34c674f20c9c
    fetch "$python" "$downloads/python-embed.zip" 91d828c2da3a029b41699e918674a0cb379c02cf20dab9c501306885f837402a
}

unpack_winfsp_tests() {
    rm -rf "${out:?}/winfsp" "${unpacked:?}"
    mkdir -p "$out/winfsp"
    7z x -y -o"$out/winfsp" "$downloads/winfsp-tests.zip" winfsp-tests-x64.exe License.txt >/dev/null
    unpack_msi "$downloads/winfsp.msi" "$unpacked"
    cp "$(find "$unpacked" -name winfsp-x64.dll | head -1)" "$out/winfsp/"
    rm -rf "${unpacked:?}"
}

unpack_sources() {
    rm -rf "${sources:?}"
    mkdir -p "$sources"
    tar xzf "$downloads/secfs.tar.gz" -C "$sources" --strip-components=1
    go -C tests build -o "../$out/srcpatch" ./cmd/srcpatch
}

build_winfstest() {
    local folder=$sources/winfstest header=$sources/winfstest_mingw.h

    rm -rf "${out:?}/winfstest"
    mkdir -p "$out/winfstest"
    "$out/srcpatch" winfstest "$folder" /usr/x86_64-w64-mingw32/include/winerror.h

    cat > "$header" <<'END'
/* For building winfstest with MinGW-w64: what MSVC's SDK headers give it. */
#include <windows.h>
typedef struct _REPARSE_DATA_BUFFER {
    ULONG ReparseTag;
    USHORT ReparseDataLength;
    USHORT Reserved;
    union {
        struct {
            USHORT SubstituteNameOffset, SubstituteNameLength, PrintNameOffset, PrintNameLength;
            ULONG Flags;
            WCHAR PathBuffer[1];
        } SymbolicLinkReparseBuffer;
        struct {
            USHORT SubstituteNameOffset, SubstituteNameLength, PrintNameOffset, PrintNameLength;
            WCHAR PathBuffer[1];
        } MountPointReparseBuffer;
        struct {
            UCHAR DataBuffer[1];
        } GenericReparseBuffer;
    };
} REPARSE_DATA_BUFFER, *PREPARSE_DATA_BUFFER;
END

    "$compiler" -O2 -municode -include "$header" -I"$folder" -o "$out/winfstest/winfstest.exe" \
        "$folder/winfstest.c" -lntdll
    cp -r "$folder/winfstest.py" "$folder/License" "$folder/t" "$out/winfstest/"
}

# Uses MinGW-w64's signal type, and leaves out the mapping of UCRT's errno (tests/cmd/srcpatch).
build_fsx() {
    local folder=$sources/fstools/src/fsx

    rm -rf "${out:?}/fsx"
    mkdir -p "$out/fsx"
    "$out/srcpatch" fsx "$folder/fsx.c"

    cat > "$folder/mingw_shim.c" <<'END'
#include <errno.h>
long random(void);
int __cdecl __acrt_errno_from_os_error(unsigned long e) { (void)e; return EIO; }
#include "win/random.c"
END

    "$compiler" -O2 -w -include stdint.h -I"$folder" -o "$out/fsx/fsx.exe" "$folder/fsx.c" "$folder/win/getopt.c" \
        "$folder/win/mman.c" "$folder/mingw_shim.c" -lntdll
}

# The embeddable Python for Windows, for running winfstest's scripts.
unpack_python() {
    rm -rf "${out:?}/python"
    mkdir -p "$out/python"
    7z x -y -o"$out/python" "$downloads/python-embed.zip" >/dev/null
}

fetch_archives
unpack_winfsp_tests
unpack_sources
build_winfstest
build_fsx
unpack_python
rm -rf "${sources:?}" "${out:?}/srcpatch"
echo "file system test suites in $out"
