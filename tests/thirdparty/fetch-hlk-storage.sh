#!/bin/bash
# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Downloads DiskIO and the libraries it needs to build/hlk-storage. This is the program that does the I/O and
# verifies the data in the "Disk Stress" and "Disk Verification" jobs of the Windows Hardware Lab Kit. DiskIO
# is in the "Device.Storage" package of the HLK. The WTT logging libraries are in "TAEF Tools", which is about
# 300 MB and only gets downloaded once. These files belong to Microsoft and are not part of volume-drivers. We
# download them from Microsoft's server, and check the packages and the extracted files against known hashes
# (HLK for Windows 11 24H2/25H2, October 2026 refresh, 10.1.26100.9818).
#
# This needs curl and msitools (msiextract).
set -euo pipefail

cd "$(dirname "$0")/../.."
. tests/thirdparty/pinned.sh

out=build/hlk-storage
packages=$out/pkg
unpacked=$out/x
storage="HLK Device.Storage Content-x86_en-us.msi"
taef="HLK TAEF Tools-x86_en-us.msi"
shared=2278e61b5b39be0734a1502f61c9c5d9.cab # also used by the IFS kit

declare -A package_hashes=(
    ["$storage"]=1b3751cd860fe87264e51260e19e882a2f90d201625b8736b7e70e18a795526e
    [084c28d4552bee694921bdd234f9cbb6.cab]=777b9de413c9b01d11415bbe8dcb73acc2af69a7044275080d0ee94376ad243b
    [$shared]=59ff9fb3508b158cfc9adc83855d52a7fdc78aac42ba8cb352e3ee4356aa3650
    [d43fac590a9ae5c30ec632086ddbb31d.cab]=aa667042154bfa5abb0f159706a20c7c94461daba0b6cc5f59c9e8e842df58dc
    ["$taef"]=a09413b4d071ea8f684a30e0fc76414a0df2d68decffbde0af7c5770d3d66d77
)

# Finds the amd64 versions in the packages using their hashes.
declare -A file_hashes=(
    [DiskIO.exe]=cdfc61c4c4b08987d76a19c5198992ae667923bd9b249fc61e36715ab2eaaf93
    [StorageDevices.dll]=6096c6f21670d86e5ba60d60907583f08b91f90474abc50028a31d08f98fa24b
    [Microsoft.WTT.Log.dll]=d5c5541d73267b758a7f68bc4373ca4e27d5f03cb8ad5e3e376ab5fd0bec5a9c
    [WTTLog.dll]=18d7bf5e0d6dea4068ceaf101956d87cfbd2418b170903eb6fdfaef417c63808
    [WTTlogcm.dll]=ad4d28797f031f3a0eaf2074ee91502c79396d08674d0fd703c59c8dfe00eed5
)

is_complete() {
    local file

    for file in "${!file_hashes[@]}"; do
        is_pinned "$out/bin/$file" "${file_hashes[$file]}" || return 1
    done
}

copy_shared_cabinet() {
    if [ -f "build/ifstest/pkg/$shared" ] && [ ! -f "$packages/$shared" ]; then
        cp "build/ifstest/pkg/$shared" "$packages/"
    fi
}

copy_files() {
    local file hash path
    local -A paths=()

    while read -r hash path; do
        paths[$hash]=$path
    done < <(find "$unpacked" -type f \( -iname '*.exe' -o -iname '*.dll' \) -print0 | xargs -0 sha256sum)

    for file in "${!file_hashes[@]}"; do
        hash=${file_hashes[$file]}
        path=${paths[$hash]:-}

        [ -n "$path" ] || die "$file ($hash) isn't in the packages"
        cp "$path" "$out/bin/$file"
    done
}

if is_complete; then
    echo "$out/bin is complete"
    exit 0
fi

command -v msiextract >/dev/null || die "needs msiextract (apt-get install msitools)"

mkdir -p "$packages"
copy_shared_cabinet
fetch_all "$HLK" "$packages" package_hashes

rm -rf "${unpacked:?}" "${out:?}/bin"
mkdir -p "$out/bin"
unpack_msi "$packages/$storage" "$unpacked/storage"
unpack_msi "$packages/$taef" "$unpacked/taef"
copy_files
rm -rf "${unpacked:?}"
echo "DiskIO in $out/bin"
