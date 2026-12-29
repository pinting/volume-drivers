#!/bin/bash
# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Downloads Microsoft's IFS test kit (IfsTest.exe) and extracts the amd64 version to build/ifstest/kit. It's
# in the "Filter.Driver" package of the Windows Hardware Lab Kit. These files belong to Microsoft and are not
# part of volume-drivers. We download them from Microsoft's server and check them against known hashes (HLK
# for Windows 11 24H2/25H2, October 2026 refresh, 10.1.26100.9818).
#
# IfsTest is linked with two logging libraries of the HLK that aren't in the kit's directory. FbsLog.dll is in
# the same package, and ntlog.dll is in a cabinet of the "Device.Storage" package, where we find it using its
# MSI file key.
#
# This needs curl, msitools (msiextract) and 7z.
set -euo pipefail

cd "$(dirname "$0")/../.."
. tests/thirdparty/pinned.sh

out=build/ifstest
kit=$out/kit
packages=$out/pkg
unpacked=$out/x
filter="HLK Filter.Driver Content-x86_en-us.msi"
storage_cabinet=2278e61b5b39be0734a1502f61c9c5d9.cab
services='*/amd64/nttest/basetest/core_file_services'

declare -A package_hashes=(
    ["$filter"]=dc154993e41d5934548fbfe31057d7729e41047a29b99f21fbc726bea51a89fd
    [a71d6782d8573a0654145c06c27cc3b3.cab]=bab8e5e8aaf6353bcdaa2856afd6de4d4e6459c8ff688d88f2c70bce1b750e1f
    [ba00d40293767a06f41411d7a914cca2.cab]=85cd3484a6daee3d0c16328d1d027965dbd900b385a72e7367efa7c529b59382
    [ba6c54205789145a9ab50b14a0024a97.cab]=1f63bfaac6b7762719c247dd68dac89d4bbb740a63b225874192e746d75aff7e
    [$storage_cabinet]=59ff9fb3508b158cfc9adc83855d52a7fdc78aac42ba8cb352e3ee4356aa3650
)

copy_kit() {
    local source

    source=$(find "$unpacked" -ipath "$services/ifs_test_kit" -type d | head -1)

    [ -n "$source" ] && [ -f "$source/ifstest.exe" ] || die "no amd64 ifs_test_kit in the package"
    cp -r "$source" "$kit"
}

copy_fbslog() {
    local library

    library=$(find "$unpacked" -ipath "$services/shared_libs/fbslog/fbslog.dll" | head -1)

    [ -n "$library" ] || die "no amd64 FbsLog.dll in the package"
    cp "$library" "$kit/FbsLog.dll"
}

copy_ntlog() {
    local key=fil5ed9c03afac312ca019fb118320634e7
    local hash=4d968240045ae304bd583a48cf35eca9de2a3048031b4fe8ab74fce1b6150eb1

    7z e -o"$unpacked" "$packages/$storage_cabinet" "$key" >/dev/null
    is_pinned "$unpacked/$key" "$hash" || die "ntlog.dll doesn't match its pinned hash"
    cp "$unpacked/$key" "$kit/ntlog.dll"
}

if [ -f "$kit/ifstest.exe" ] && [ -f "$kit/ntlog.dll" ]; then
    echo "$kit/ifstest.exe is there"
    exit 0
fi

command -v msiextract >/dev/null || die "needs msiextract (apt-get install msitools)"

mkdir -p "$packages"
fetch_all "$HLK" "$packages" package_hashes

rm -rf "${unpacked:?}" "${kit:?}"
unpack_msi "$packages/$filter" "$unpacked"
copy_kit
copy_fbslog
copy_ntlog
rm -rf "${unpacked:?}"
echo "IFS test kit in $kit"
