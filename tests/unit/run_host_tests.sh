#!/usr/bin/env bash
# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi
# Host-side unit tests: crypto engine KATs/oracle vectors and libluks against real
# cryptsetup-made images; WinBtrfsFork's checks of metadata against real file systems.
#
# Needs: gcc, go, cryptsetup, mkfs.{ntfs,exfat,vfat,ext4,btrfs}, sgdisk, sfdisk. The inputs (vectors,
# images) come from tests/cmd/unitgen.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRC="$(cd "$HERE/../../luks/src" && pwd)"
if [[ -z "${WORK:-}" ]]; then # (one that the caller names stays)
    WORK="$(mktemp -d)"
    trap 'rm -rf "$WORK"' EXIT
fi
BIN_DIR="${BIN_DIR:-$WORK}"
mkdir -p "$WORK" "$BIN_DIR"
INC="-I$SRC/common -I$SRC/lib -I$SRC/lib/argon2"
ARGON2="$SRC/lib/argon2/argon2.c $SRC/lib/argon2/core.c $SRC/lib/argon2/encoding.c $SRC/lib/argon2/opt.c $SRC/lib/argon2/thread.c $SRC/lib/argon2/blake2/blake2b.c"
LIB="$SRC/lib/luks_af.c $SRC/lib/luks_hash.c $SRC/lib/luks_header.c $SRC/lib/luks_json.c $SRC/lib/luks_util.c $SRC/common/luks_crypto.c $SRC/common/sha256.c"

(cd "$HERE/.." && go build -o "$BIN_DIR/unitgen" ./cmd/unitgen)
"$BIN_DIR/unitgen" crypto-vectors > "$WORK/vectors.txt"
"$BIN_DIR/unitgen" luks-images "$WORK/images"
# the driver's self-test vectors are committed: they must be what unitgen makes
"$BIN_DIR/unitgen" selftest | diff -u "$SRC/common/luks_selftest_vectors.h" - >/dev/null || {
    echo "luks/src/common/luks_selftest_vectors.h is stale: tests/cmd/unitgen selftest > luks/src/common/luks_selftest_vectors.h" >&2; exit 1; }

# Sanitizer build, then the release build's -O3 without sanitizers: UBSan's
# instrumentation hides optimizer-exploited UB (the old sha256.c schedule bug).
for flavor in asan o3; do
    if [[ $flavor == asan ]]; then
        CFLAGS="-O2 -g -Wall -Wextra -fsanitize=address,undefined -fno-omit-frame-pointer"
    else
        CFLAGS="-O3 -Wall -Wextra"
    fi
    echo "== crypto engine ($flavor) =="
    gcc $CFLAGS $INC -o "$BIN_DIR/luks_crypto_test_$flavor" "$HERE/luks_crypto_test.c" "$SRC/common/sha256.c"
    "$BIN_DIR/luks_crypto_test_$flavor" "$WORK/vectors.txt"
    echo "== driver crypto self-test ($flavor) =="
    gcc $CFLAGS $INC -o "$BIN_DIR/selftest_$flavor" "$HERE/selftest_main.c" "$SRC/common/luks_crypto.c" "$SRC/common/luks_selftest.c" "$SRC/common/sha256.c"
    "$BIN_DIR/selftest_$flavor"
    echo "== libluks ($flavor) =="
    gcc $CFLAGS $INC -pthread -o "$BIN_DIR/luks_user_test_$flavor" "$HERE/luks_user_test.c" $LIB $ARGON2
    "$BIN_DIR/luks_user_test_$flavor" "$WORK/images/manifest.txt"
done

echo "== detached-header device check =="
F="$WORK/foreign"
rm -rf "$F"; mkdir -p "$F"
gcc -O2 -Wall -Wextra -fsanitize=address,undefined $INC -o "$BIN_DIR/luks_foreign_test" "$HERE/luks_foreign_test.c" "$SRC/common/luks_foreign.c"
mk() { truncate -s 64M "$F/$1"; }
mk ntfs; mkfs.ntfs -q -F -f "$F/ntfs" >/dev/null 2>&1
mk exfat; mkfs.exfat "$F/exfat" >/dev/null
mk fat32; mkfs.vfat -F 32 "$F/fat32" >/dev/null
mk fat16; mkfs.vfat -F 16 "$F/fat16" >/dev/null
mk ext4; mkfs.ext4 -q -F "$F/ext4" >/dev/null
mk btrfs; truncate -s 128M "$F/btrfs"; mkfs.btrfs -q -f "$F/btrfs" >/dev/null
mk swap; mkswap "$F/swap" >/dev/null 2>&1
mk gpt; sgdisk -n 1:2048:+16M -t 1:8300 "$F/gpt" >/dev/null
mk mbr; echo 'start=2048, size=32768, type=83' | sfdisk -q "$F/mbr" >/dev/null
mk luks; echo -n pw | cryptsetup luksFormat -q --type luks2 --pbkdf pbkdf2 --pbkdf-force-iterations 1000 --key-file - "$F/luks"
mk zero
head -c 64M /dev/urandom > "$F/random"
uuid=$(cryptsetup luksUUID "$F/luks" | tr -d -)
"$BIN_DIR/luks_foreign_test" 512 - found "$F"/ntfs "$F"/exfat "$F"/fat32 "$F"/fat16 "$F"/ext4 "$F"/btrfs "$F"/swap "$F"/gpt "$F"/mbr "$F"/luks
"$BIN_DIR/luks_foreign_test" 4096 - found "$F"/gpt "$F"/mbr
"$BIN_DIR/luks_foreign_test" 512 "$uuid" clean "$F"/luks "$F"/zero "$F"/random
"$BIN_DIR/luks_foreign_test" random

echo "== WinBtrfsFork's checks of metadata: nothing that mkfs.btrfs makes is refused =="
B="$WORK/btrfs"
rm -rf "$B"; mkdir -p "$B/src/d" "$B/seeds"
for i in $(seq 1 200); do echo "$i" > "$B/src/d/a file with a longer name $i"; done
head -c 3M /dev/urandom > "$B/src/random"; seq 1 300000 > "$B/src/text"; truncate -s 5M "$B/src/hole"
ln "$B/src/text" "$B/src/hard"; ln -s text "$B/src/soft"; setfattr -n user.x -v y "$B/src/text" 2>/dev/null || true
gcc -O2 -g -Wall -fsanitize=address,undefined -fno-sanitize=alignment -I"$HERE/../../btrfs/src" \
    -o "$BIN_DIR/btrfs_items_test" "$HERE/btrfs_items_test.c" "$HERE/../../btrfs/src/checkitem.c"
n=0
for o in "-m dup" "-m single -d raid0" "-m raid1 -d raid1" "-m raid1c3 -d raid1c4" "-m raid10 -d raid10" "-m raid5 -d raid5" \
         "-m raid6 -d raid6" "-n 4096" "-n 65536" "--mixed" "--compress zstd" "--csum xxhash" "-O block-group-tree" "-O ^no-holes"; do
    n=$((n + 1))
    disks=("$B/$n.1")
    src=(-r "$B/src")
    [[ $o == *raid* ]] && { disks+=("$B/$n.2" "$B/$n.3" "$B/$n.4"); src=(); } # (files only fit on one device)
    truncate -s 300M "${disks[@]}"
    mkfs.btrfs -q -f $o "${src[@]}" "${disks[@]}" >"$B/mkfs.log" 2>&1 || { echo "mkfs.btrfs $o:"; cat "$B/mkfs.log"; exit 1; }
    "$BIN_DIR/btrfs_items_test" --seeds "$B/seeds" "${disks[0]}"
    rm -f "${disks[@]}"
done

echo "host tests passed"
