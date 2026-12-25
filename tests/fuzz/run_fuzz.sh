#!/usr/bin/env bash
# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi
# Fuzzes libluks' parsing of untrusted disk contents with libFuzzer (ASan + UBSan):
#   fuzz_json    the JSON parser and its accessors
#   fuzz_header  luks_read_header on a device made of the input
#   fuzz_unlock  luks_read_header and luks_unlock (costs capped) on a device made of the input
#   fuzz_ext4    WinExt4's core: mount (journal replay included) and walk a device made of the input
#   fuzz_ext4rw  WinExt4's core: operations on a damaged file system, mounted read-write
#   fuzz_btrfs   WinBtrfsFork's checks of metadata: a damaged tree block or superblock
# Seeds come from the cryptsetup-made images of the unit tests; corpora grow in
# $FUZZ_OUT/corpus_* across runs, crashes land in $FUZZ_OUT/crashes.
#
# usage: run_fuzz.sh [SECONDS per target, default 60] [IMAGES dir, default: made by unitgen]
# Needs clang with libFuzzer (Ubuntu: clang libclang-rt-dev), go, cryptsetup.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
SRC="$ROOT/luks/src"
SECONDS_PER_TARGET="${1:-60}"
OUT="${FUZZ_OUT:-/tmp/volume-drivers/fuzz}"
BIN="${FUZZ_BIN:-$ROOT/build/fuzz}"
IMAGES="${2:-}"
mkdir -p "$BIN" "$OUT/crashes" "$OUT/corpus_json" "$OUT/corpus_header" "$OUT/corpus_unlock" "$OUT/corpus_ext4" "$OUT/corpus_ext4rw" "$OUT/corpus_btrfs"

INC="-I$SRC/common -I$SRC/lib -I$SRC/lib/argon2"
ARGON2="$SRC/lib/argon2/argon2.c $SRC/lib/argon2/core.c $SRC/lib/argon2/encoding.c $SRC/lib/argon2/opt.c $SRC/lib/argon2/thread.c $SRC/lib/argon2/blake2/blake2b.c"
LIB="$SRC/lib/luks_af.c $SRC/lib/luks_hash.c $SRC/lib/luks_header.c $SRC/lib/luks_json.c $SRC/lib/luks_util.c $SRC/common/luks_crypto.c $SRC/common/sha256.c"
CFLAGS="-g -O1 -fsanitize=fuzzer,address,undefined -fno-sanitize-recover=undefined -fno-omit-frame-pointer"

echo "== building the fuzz targets =="
clang $CFLAGS $INC -o "$BIN/fuzz_json" "$HERE/fuzz_json.c" $LIB $ARGON2 -pthread
clang $CFLAGS $INC -DPARSE_ONLY -o "$BIN/fuzz_header" "$HERE/fuzz_header.c" $LIB $ARGON2 -pthread
clang $CFLAGS $INC -o "$BIN/fuzz_unlock" "$HERE/fuzz_header.c" $LIB $ARGON2 -pthread
E4CORE="$ROOT/ext4/src/core"
E4HOST="$ROOT/tests/unit/ext4/host"
clang $CFLAGS -I"$E4CORE" -I"$E4HOST" -o "$BIN/fuzz_ext4" "$HERE/fuzz_ext4.c" "$E4HOST/os_host.c" "$E4CORE"/*.c -pthread
# (checksums aren't checked: damage has to get past them)
RWCORE="$BIN/core_nocsum"
rm -rf "$RWCORE"; cp -r "$E4CORE" "$RWCORE"
perl -0pi -e 's/if \(!fs->csum[^\n]*\)\n        return true;/return true;/g; s/fs->csum && (h->h_checksum|m->mmp_checksum|t->ob_checksum) !=/0 \&\& $1 !=/g; s/\(fs->csum \|\| fs->gdt_csum\) && gd->bg_checksum/0 \&\& gd->bg_checksum/g' "$RWCORE"/{csum,xattr,mmp,orphan,super}.c
off=$(diff -r "$E4CORE" "$RWCORE" | grep -c '^>' || true)
[[ $off == 8 ]] || { echo "run_fuzz: $off of the 8 checks of checksums in WinExt4 are off: the pattern above no longer fits its source" >&2; exit 1; }
clang $CFLAGS -w -I"$RWCORE" -I"$E4HOST" -o "$BIN/fuzz_ext4rw" "$HERE/fuzz_ext4rw.c" "$E4HOST/os_host.c" "$RWCORE"/*.c -pthread
clang $CFLAGS -fno-sanitize=alignment -I"$ROOT/btrfs/src" -o "$BIN/fuzz_btrfs" "$HERE/fuzz_btrfs.c" "$ROOT/btrfs/src/checkitem.c"
clang -O1 -w -I"$E4CORE" -I"$E4HOST" -o "$BIN/e4walk" "$E4HOST"/*.c "$E4CORE"/*.c -pthread

if [[ -z "$IMAGES" ]]; then
    IMAGES="$OUT/images"
    if [[ ! -f "$IMAGES/manifest.txt" ]]; then
        (cd "$ROOT/tests" && go build -o "$BIN/unitgen" ./cmd/unitgen)
        "$BIN/unitgen" luks-images "$IMAGES" >/dev/null
    fi
fi

echo "== seeds from $IMAGES =="
SEEDS="$OUT/seeds"
bash "$HERE/ext4_seeds.sh" "$OUT/ext4rw_images" "$BIN/e4walk"
rm -rf "$SEEDS"; mkdir -p "$SEEDS/ext4rw" "$SEEDS/json" "$SEEDS/header" "$SEEDS/unlock" "$SEEDS/ext4"
for img in "$IMAGES"/*.img; do
    n="$(basename "$img" .img)"
    head -c 1048576 "$img" > "$SEEDS/unlock/$n"            # header and key slots (even length: re-signed)
    hdr=4096                                                # LUKS1: the header and the key slot table
    if [[ "$(head -c 6 "$img" | od -An -tx1 | tr -d ' \n')" == "4c554b53babe" ]]; then
        hs=$(( $(od -An -tu8 --endian=big -j8 -N8 "$img") ))
        if (( hs > 4096 && hs <= 4194304 )); then
            hdr=$((2 * hs))                                 # both LUKS2 headers
            dd if="$img" bs=1 skip=4096 count=$((hs - 4096)) status=none | tr -d '\000' > "$SEEDS/json/$n.json"
        fi
    fi
    head -c $hdr "$img" > "$SEEDS/header/$n"
    head -c $((hdr - 1)) "$img" > "$SEEDS/header/$n.raw"     # odd length: checksums as they are
done
# ext4: small images whose metadata fits in their first MiB (the rest is cut off)
mkdir -p "$SEEDS/ext4"
E4SRC="$SEEDS/ext4src"
mkdir -p "$E4SRC/d/e"; echo hi > "$E4SRC/a"; ln -sf a "$E4SRC/l"; seq 1 300 > "$E4SRC/d/e/f"
for i in $(seq 1 80); do : > "$E4SRC/d/n$i"; done
i=0
for o in "" "-O inline_data" "-O ^metadata_csum" "-t ext2" "-O ^has_journal" "-O casefold" "-O ^64bit,^metadata_csum"; do
    img="$SEEDS/ext4/s$i.img"; i=$((i+1))
    truncate -s 4M "$img"
    mkfs.ext4 -q -F -b 1024 -N 128 -J size=1 $o -d "$E4SRC" "$img" 2>/dev/null || mkfs.ext4 -q -F -b 1024 -N 128 $o -d "$E4SRC" "$img" >/dev/null
    e2fsck -fyD "$img" >/dev/null 2>&1 || true
    truncate -s 1M "$img"
done
# a superblock that a power cut has left half written: with backups in the first MiB to go by, and with one group
for g in 256 512 8192; do
    img="$SEEDS/ext4/torn$g.img"
    truncate -s 4M "$img"
    mkfs.ext4 -q -F -b 1024 -g $g -N 128 -J size=1 -O metadata_csum,^resize_inode -d "$E4SRC" "$img"
    truncate -s 1M "$img"
    printf '\377\377' | dd of="$img" bs=1 seek=$((1024 + 12)) conv=notrunc status=none # (the number of free blocks)
done
rm -rf "$E4SRC"
# btrfs: tree blocks that the unit test has picked
mkdir -p "$SEEDS/btrfs"
cp "$IMAGES/../btrfs/seeds/"* "$SEEDS/btrfs/" 2>/dev/null || echo "(no seeds for fuzz_btrfs: run tests/unit/run_host_tests.sh first)"
echo "$(ls "$SEEDS/header" | wc -l) header, $(ls "$SEEDS/unlock" | wc -l) unlock, $(ls "$SEEDS/json" | wc -l) JSON seeds"

rc=0
export E4_SEEDS="$OUT/ext4rw_images"
export ASAN_OPTIONS="quarantine_size_mb=64${ASAN_OPTIONS:+:$ASAN_OPTIONS}" # less memory: others need it too
for t in json header unlock ext4 ext4rw btrfs; do
    echo "== fuzz_$t: $SECONDS_PER_TARGET s =="
    opts=(-max_len=1048576)
    [[ $t == btrfs ]] && opts=(-max_len=16384 -len_control=0) # (one tree block)
    if ! "$BIN/fuzz_$t" -max_total_time="$SECONDS_PER_TARGET" -timeout=20 -rss_limit_mb=1024 "${opts[@]}" \
        -print_final_stats=1 -artifact_prefix="$OUT/crashes/${t}-" "$OUT/corpus_$t" "$SEEDS/$t" 2> "$OUT/fuzz_$t.log"; then
        echo "fuzz_$t FOUND A PROBLEM:" >&2
        grep -E 'ERROR|SUMMARY|runtime error|Test unit written' "$OUT/fuzz_$t.log" | head -20 >&2
        rc=1
    fi
    grep -E '^stat::number_of_executed_units|^stat::new_units_added|cov: ' "$OUT/fuzz_$t.log" | tail -3
done
[[ $rc == 0 ]] && echo "fuzzing found nothing; corpora in $OUT"
exit $rc
