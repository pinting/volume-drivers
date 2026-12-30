#!/usr/bin/env bash
# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Runs the unit tests on the host. These test the encryption code using known answers and test vectors,
# libluks using headers created by cryptsetup and the other way round, the check for foreign signatures, and WinBtrfsFork's checks of
# metadata using real filesystems.
#
# This needs gcc, go, cryptsetup, mkfs.{ntfs,exfat,vfat,ext4,btrfs}, sgdisk and sfdisk. The vectors and images
# are created by tests/cmd/unitgen. If WORK is set it's used as the directory for all files, rather than a
# temporary one. BIN_DIR is the directory for the programs.

set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
luks="$(cd "$here/../../luks/src" && pwd)"
btrfs="$(cd "$here/../../btrfs/src" && pwd)"

includes=(-I"$here" -I"$luks/common" -I"$luks/lib" -I"$luks/lib/argon2")
crypto=("$luks/common/luks_crypto.c" "$luks/common/sha256.c")
argon2=("$luks/lib/argon2/"{argon2,core,encoding,opt,thread}.c "$luks/lib/argon2/blake2/blake2b.c")
libluks=("$luks/lib/"luks_{af,create,hash,header,json,util}.c "${crypto[@]}" "${argon2[@]}")

# compile NAME SOURCE...: uses the compiler flags in $flags.
compile() {
    local name="$1"
    shift

    gcc "${flags[@]}" -Wall -Wextra -Wno-type-limits "${includes[@]}" -o "$bin/$name" "$@" -pthread
}

make_inputs() {
    (cd "$here/.." && go build -o "$bin/unitgen" ./cmd/unitgen)

    "$bin/unitgen" crypto-vectors > "$work/vectors.txt"
    "$bin/unitgen" luks-images "$work/images"

    # the vectors for the driver's self-test are in the repository, so check that they're the same as those
    # created by unitgen
    if ! "$bin/unitgen" selftest | diff -u "$luks/common/luks_selftest_vectors.h" - > /dev/null; then
        echo "luks/src/common/luks_selftest_vectors.h is stale: write tests/cmd/unitgen selftest's output there" >&2

        return 1
    fi
}

test_luks() {
    echo "== WinLUKS ($1) =="

    compile luks_crypto_test "$here/luks_crypto_test.c" "$luks/common/sha256.c"
    compile selftest "$here/selftest_main.c" "$luks/common/luks_selftest.c" "${crypto[@]}"
    compile luks_user_test "$here/luks_user_test.c" "${libluks[@]}"
    compile luks_images_test "$here/luks_images_test.c" "${libluks[@]}"

    "$bin/luks_crypto_test" "$work/vectors.txt"
    "$bin/selftest"
    "$bin/luks_user_test"
    "$bin/luks_images_test" "$work/images/manifest.txt"
}

# Creates containers over old data, and has cryptsetup open them.
test_luks_create() {
    local img="$work/new.img" sector kdf

    echo "== creating LUKS containers =="

    compile luks_create_test "$here/luks_create_test.c" "${libluks[@]}"

    for sector in 512 4096; do
        for kdf in pbkdf2 argon2id; do
            head -c 32M /dev/zero | tr '\0' '\377' > "$img"
            "$bin/luks_create_test" "$img" "$sector" "$kdf"
            printf 'Straße 7' | cryptsetup open --test-passphrase --key-file - "$img"
            cryptsetup luksDump "$img" > "$work/dump.txt"

            for line in 'Label:.*Backup' "sector: $sector " 'cipher: aes-xts-plain64' 'Priority:.*normal' "PBKDF: .*$kdf"; do
                grep -q "$line" "$work/dump.txt" || { echo "no \"$line\" in:"; cat "$work/dump.txt"; return 1; }
            done

            # it can also be changed, such as by adding a passphrase
            printf 'Straße 7' > "$work/pass"
            printf second | cryptsetup luksAddKey -q --pbkdf pbkdf2 --pbkdf-force-iterations 1000 --key-file "$work/pass" "$img" -
            printf second | cryptsetup open --test-passphrase --key-file - "$img"
        done
    done

    rm -f "$img" "$work/pass"
}

make_foreign_images() {
    rm -rf "$foreign"
    mkdir -p "$foreign"
    cd "$foreign"
    truncate -s 64M ntfs exfat fat32 fat16 ext4 swap gpt mbr luks zero
    truncate -s 128M btrfs

    mkfs.ntfs -q -F -f ntfs > /dev/null 2>&1
    mkfs.exfat exfat > /dev/null
    mkfs.vfat -F 32 fat32 > /dev/null
    mkfs.vfat -F 16 fat16 > /dev/null
    mkfs.ext4 -q -F ext4 > /dev/null
    mkfs.btrfs -q -f btrfs > /dev/null
    mkswap swap > /dev/null 2>&1
    sgdisk -n 1:2048:+16M -t 1:8300 gpt > /dev/null
    echo 'start=2048, size=32768, type=83' | sfdisk -q mbr > /dev/null
    echo -n pw | cryptsetup luksFormat -q --type luks2 --pbkdf pbkdf2 --pbkdf-force-iterations 1000 --key-file - luks
    head -c 64M /dev/urandom > random
}

test_foreign_signatures() {
    local foreign="$work/foreign" uuid

    echo "== the check of a detached header's device =="

    compile luks_foreign_test "$here/luks_foreign_test.c" "$luks/common/luks_foreign.c"
    (make_foreign_images)

    uuid="$(cryptsetup luksUUID "$foreign/luks" | tr -d -)"

    "$bin/luks_foreign_test" 512 - found "$foreign"/{ntfs,exfat,fat32,fat16,ext4,btrfs,swap,gpt,mbr,luks}
    "$bin/luks_foreign_test" 4096 - found "$foreign"/{gpt,mbr}
    "$bin/luks_foreign_test" 512 "$uuid" clean "$foreign"/{luks,zero,random}
    "$bin/luks_foreign_test" random
}

make_btrfs_source() {
    mkdir -p "$1/d"

    for i in $(seq 1 200); do
        echo "$i" > "$1/d/a file with a longer name $i"
    done

    head -c 3M /dev/urandom > "$1/random"
    seq 1 300000 > "$1/text"
    truncate -s 5M "$1/hole"
    ln "$1/text" "$1/hard"
    ln -s text "$1/soft"
    setfattr -n user.x -v y "$1/text" 2> /dev/null || true # not supported by all filesystems on the host
}

# check_btrfs OPTIONS: checks a filesystem created using these options for mkfs.btrfs. Files can only be added
# if there's a single device.
check_btrfs() {
    local disks=("$folder/1") source=(--rootdir "$folder/source")

    if [[ "$1" == *raid* ]]; then
        disks+=("$folder"/{2,3,4})
        source=()
    fi

    truncate -s 300M "${disks[@]}"

    # shellcheck disable=SC2086
    if ! mkfs.btrfs -q -f $1 "${source[@]}" "${disks[@]}" > "$folder/mkfs.log" 2>&1; then
        echo "mkfs.btrfs $1:"
        cat "$folder/mkfs.log"

        return 1
    fi

    "$bin/btrfs_items_test" --seeds "$folder/seeds" "${disks[0]}"
    rm -f "${disks[@]}"
}

test_btrfs() {
    local folder="$work/btrfs" options

    echo "== WinBtrfsFork's checks of metadata: nothing that mkfs.btrfs makes is refused =="

    rm -rf "$folder"
    mkdir -p "$folder/seeds"
    make_btrfs_source "$folder/source"

    includes+=(-I"$btrfs")
    flags+=(-fno-sanitize=alignment)
    compile btrfs_items_test "$here/btrfs_items_test.c" "$btrfs/checkitem.c"

    for options in "-m dup" "-m single -d raid0" "-m raid1 -d raid1" "-m raid1c3 -d raid1c4" "-m raid10 -d raid10" \
        "-m raid5 -d raid5" "-m raid6 -d raid6" "-n 4096" "-n 65536" "--mixed" "--compress zstd" "--csum xxhash" \
        "-O block-group-tree" "-O ^no-holes"; do
        check_btrfs "$options"
    done
}

if [[ -z "${WORK:-}" ]]; then
    WORK="$(mktemp -d)"
    trap 'rm -rf "$WORK"' EXIT
fi

work="$WORK"
bin="${BIN_DIR:-$WORK}"
mkdir -p "$work" "$bin"

make_inputs

# Also test the release build's -O3 without sanitizers, as UBSan's instrumentation hides undefined behaviour
# that the optimizer takes advantage of. This was the case for an old bug in the message schedule in sha256.c.
flags=(-O3)
test_luks "-O3"

flags=(-O2 -g -fsanitize=address,undefined -fno-omit-frame-pointer)
test_luks "with the sanitizers"
test_luks_create
test_foreign_signatures
test_btrfs

echo "host tests passed"
