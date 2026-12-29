#!/usr/bin/env bash
# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Fuzzes the code that reads untrusted disks, using libFuzzer with ASan and UBSan:
#
#   fuzz_json      libluks: the JSON parser and its accessors
#   fuzz_header    libluks: luks_read_header with the input as the device
#   fuzz_unlock    libluks: luks_read_header and luks_unlock (with limited costs) with the input as the device
#   fuzz_ext4      WinExt4's core: mounts the input, including journal replay, and reads everything
#   fuzz_ext4rw    WinExt4's core: operations on a corrupted filesystem that's mounted read-write
#   fuzz_btrfs     WinBtrfsFork's checks of metadata: corrupted tree blocks and superblocks
#
# usage: run_fuzz.sh [SECONDS] [IMAGES]
#
# SECONDS is the time for each target (default 60). IMAGES is the directory with the images for the unit
# tests, which are created by unitgen if it's not given. The corpora in $FUZZ_OUT/corpus_* are kept and
# extended by each run, and crashes are saved to $FUZZ_OUT/crashes. This needs clang with libFuzzer (on
# Ubuntu: clang libclang-rt-dev), go, cryptsetup and e2fsprogs.

set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "$here/../.." && pwd)"
seconds="${1:-60}"
images="${2:-}"
out="${FUZZ_OUT:-/tmp/volume-drivers/fuzz}"
bin="${FUZZ_BIN:-$root/build/fuzz}"
seeds="$out/seeds"
targets=(json header unlock ext4 ext4rw btrfs)

flags=(-g -O1 -fsanitize=fuzzer,address,undefined -fno-sanitize-recover=undefined -fno-omit-frame-pointer)
core="$root/ext4/src/core"
host="$root/tests/unit/ext4/host"

build_luks() {
    local luks="$root/luks/src"
    local includes=(-I"$luks/common" -I"$luks/lib" -I"$luks/lib/argon2")
    local sources=(
        "$luks/lib/"luks_{af,hash,header,json,util}.c
        "$luks/common/"{luks_crypto,sha256}.c
        "$luks/lib/argon2/"{argon2,core,encoding,opt,thread}.c
        "$luks/lib/argon2/blake2/blake2b.c"
    )

    clang "${flags[@]}" "${includes[@]}" -o "$bin/fuzz_json" "$here/fuzz_json.c" "${sources[@]}" -pthread
    clang "${flags[@]}" "${includes[@]}" -DPARSE_ONLY -o "$bin/fuzz_header" "$here/fuzz_header.c" "${sources[@]}" \
        -pthread
    clang "${flags[@]}" "${includes[@]}" -o "$bin/fuzz_unlock" "$here/fuzz_header.c" "${sources[@]}" -pthread
}

# Creates a copy of WinExt4's core that doesn't verify checksums, as otherwise corrupted data would never get
# past them.
copy_core() {
    local copy="$1" count

    rm -rf "$copy"
    cp -r "$core" "$copy"

    perl -0pi -e '
        s/if \(!fs->csum[^\n]*\)\n        return true;/return true;/g;
        s/fs->csum && (h->h_checksum|m->mmp_checksum|t->ob_checksum) !=/0 \&\& $1 !=/g;
        s/\(fs->csum \|\| fs->gdt_csum\) && gd->bg_checksum/0 \&\& gd->bg_checksum/g' \
        "$copy"/{csum,xattr,mmp,orphan,super}.c

    count=$(diff -r "$core" "$copy" | grep -c '^>' || true)

    if [[ $count != 8 ]]; then
        echo "$count of the 8 checks of checksums in WinExt4 are off: the pattern no longer fits its source" >&2

        return 1
    fi
}

build_ext4() {
    local includes=(-I"$host" -I"$here/ext4rw") unchecked="$bin/core_nocsum"

    copy_core "$unchecked"

    clang "${flags[@]}" -I"$core" "${includes[@]}" -o "$bin/fuzz_ext4" "$here/fuzz_ext4.c" "$host"/os_*.c "$core"/*.c \
        -pthread

    clang "${flags[@]}" -w -I"$unchecked" "${includes[@]}" -o "$bin/fuzz_ext4rw" "$here"/ext4rw/*.c "$host"/os_*.c \
        "$unchecked"/*.c -pthread

    clang -O1 -w -I"$core" "${includes[@]}" -o "$bin/e4walk" "$host"/*.c "$core"/*.c -pthread
}

build_btrfs() {
    local source="$root/btrfs/src"

    clang "${flags[@]}" -fno-sanitize=alignment -I"$source" -o "$bin/fuzz_btrfs" "$here/fuzz_btrfs.c" \
        "$source/checkitem.c"
}

find_images() {
    [[ -z "$images" ]] || return 0

    images="$out/images"

    if [[ ! -f "$images/manifest.txt" ]]; then
        (cd "$root/tests" && go build -o "$bin/unitgen" ./cmd/unitgen)

        "$bin/unitgen" luks-images "$images" > /dev/null
    fi
}

# Prints the size of an image's header, i.e. LUKS1's header with its key slot table, or both LUKS2 headers.
get_header_size() {
    local magic size

    magic="$(head -c 6 "$1" | od -An -tx1 | tr -d ' \n')"
    size=$(($(od -An -tu8 --endian=big -j8 -N8 "$1")))

    if [[ "$magic" == "4c554b53babe" ]] && ((size > 4096 && size <= 4194304)); then
        echo $((2 * size))
    else
        echo 4096
    fi
}

make_luks_seeds() {
    local image name size

    mkdir -p "$seeds"/{json,header,unlock}

    for image in "$images"/*.img; do
        name="$(basename "$image" .img)"
        size=$(get_header_size "$image")

        head -c 1048576 "$image" > "$seeds/unlock/$name" # header and key slots; an even length means that the checksums get updated
        head -c "$size" "$image" > "$seeds/header/$name"
        head -c $((size - 1)) "$image" > "$seeds/header/$name.raw" # an odd length means that the checksums are left as they are

        if ((size > 4096)); then
            head -c $((size / 2)) "$image" | tail -c +4097 | tr -d '\000' > "$seeds/json/$name.json"
        fi
    done
}

# make_ext4_image NAME OPTIONS: creates a small filesystem whose metadata fits into the first MiB, and cuts
# off the rest.
make_ext4_image() {
    local image="$seeds/ext4/$1.img"
    local common=(-q -F -b 1024 -N 128 -d "$source")

    truncate -s 4M "$image"

    # not all of them can have a journal
    # shellcheck disable=SC2086
    mkfs.ext4 "${common[@]}" -J size=1 $2 "$image" 2> /dev/null || mkfs.ext4 "${common[@]}" $2 "$image" > /dev/null
    e2fsck -fyD "$image" > /dev/null 2>&1 || true
    truncate -s 1M "$image"
}

make_ext4_seeds() {
    local source="$out/ext4_source" number=0 options size

    rm -rf "$source"
    mkdir -p "$seeds/ext4" "$source/d/e"
    echo hi > "$source/a"
    ln -s a "$source/l"
    seq 1 300 > "$source/d/e/f"
    touch "$source"/d/n{1..80}

    for options in "" "-O inline_data" "-O ^metadata_csum" "-t ext2" "-O ^has_journal" "-O casefold" \
        "-O ^64bit,^metadata_csum"; do
        make_ext4_image "s$number" "$options"
        number=$((number + 1))
    done

    # Superblocks that were half written during a power cut, one with backups in the first MiB and one on a
    # volume with a single group.
    for size in 256 512 8192; do
        make_ext4_image "torn$size" "-g $size -O metadata_csum,^resize_inode"
        # number of free blocks
        printf '\377\377' | dd of="$seeds/ext4/torn$size.img" bs=1 seek=$((1024 + 12)) conv=notrunc status=none
    done

    rm -rf "$source"
}

make_seeds() {
    echo "== seeds from $images =="

    rm -rf "$seeds"
    mkdir -p "$seeds"/{ext4rw,btrfs}
    bash "$here/ext4_seeds.sh" "$out/ext4rw_images" "$bin/e4walk"
    make_luks_seeds
    make_ext4_seeds

    # tree blocks chosen by the unit test
    cp "$images/../btrfs/seeds/"* "$seeds/btrfs/" 2> /dev/null ||
        echo "(no seeds for fuzz_btrfs: run tests/unit/run_host_tests.sh first)"
}

fuzz() {
    local target="$1" log="$out/fuzz_$1.log"
    local options=(-max_len=1048576)

    if [[ $target == btrfs ]]; then
        options=(-max_len=16384 -len_control=0) # one tree block
    fi

    echo "== fuzz_$target: $seconds s =="

    if ! "$bin/fuzz_$target" -max_total_time="$seconds" -timeout=20 -rss_limit_mb=1024 "${options[@]}" \
        -print_final_stats=1 -artifact_prefix="$out/crashes/$target-" "$out/corpus_$target" "$seeds/$target" \
        2> "$log"; then
        echo "fuzz_$target FOUND A PROBLEM:" >&2
        grep -E 'ERROR|SUMMARY|runtime error|Test unit written' "$log" | head -20 >&2
        failed=1
    fi

    grep -E '^stat::number_of_executed_units|^stat::new_units_added|cov: ' "$log" | tail -3
}

mkdir -p "$bin" "$out/crashes" "${targets[@]/#/$out/corpus_}"

echo "== building the fuzz targets =="

build_luks
build_ext4
build_btrfs
find_images
make_seeds

export E4_SEEDS="$out/ext4rw_images"
export ASAN_OPTIONS="quarantine_size_mb=64${ASAN_OPTIONS:+:$ASAN_OPTIONS}" # use less memory, as others need it too
failed=0

for target in "${targets[@]}"; do
    fuzz "$target"
done

if [[ $failed == 0 ]]; then
    echo "fuzzing found nothing; corpora in $out"
fi

exit $failed
