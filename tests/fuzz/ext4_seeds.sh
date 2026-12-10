#!/usr/bin/env bash
# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi
# The images fuzz_ext4rw starts from: small file systems of many feature sets, with every kind
# of structure in them (hash trees, deep extent trees, indirect blocks, xattrs, orphans), each
# unmounted cleanly and with its journal full. usage: ext4_seeds.sh DIR E4WALK
set -euo pipefail
DIR="$1"; E4WALK="$2"
rm -rf "$DIR"; mkdir -p "$DIR"

script() { # $1: the last line
    echo "mkdir /d 755"; echo "mkdir /d/e 755"; echo "mkdir /h 755"
    echo "create /a 644"; echo "write /a 0 40 1"
    echo "create /file 644"; echo "write /file 0 5000 2"
    echo "symlink /l a"; echo "symlink /slow $(printf 'x%.0s' {1..150})"
    for i in $(seq 128 200); do echo "try create /h/$(printf 'name-%03u-%0*d' $i $(( (i & 3) == 3 ? 220 : 40 )) 0) 644"; done
    echo "create /frag 644"; for i in $(seq 0 2 160); do echo "try falloc /frag $((i * 1024)) 1024 0"; done
    echo "create /big 644"; echo "try falloc /big 0 300000 0"
    echo "create /sparse 644"; echo "try write /sparse 70000 10 3"; echo "try write /sparse 3000000 10 3"
    echo "create /x 644"; for n in 1 30 400; do echo "try setxattr /x user.x$n $n 1"; done
    echo "create /ea2 644"; echo "try setxattr /ea2 user.x1 3000 1"; echo "try setxattr /ea2 user.x2 30 1"
    echo "link /a /d/n1"; echo "create /n2long 644"; echo "try falloc /n2long 0 90000 0"; echo "hold /n2long"; echo "unlink /n2long"
    echo "create /in 644"; echo "write /in 0 60 5"
    echo "commit"
    for i in 1 2 3; do echo "create /d/e/n$i 644"; echo "try setxattr /d/e/n$i user.x1 200 1"; done
    echo "unlink /h/$(printf 'name-%03u-%0*d' 130 40 0)"; echo "rename /d/n1 /d/e/file"; echo "trunc /big 5000"
    echo "commit"
    [ -z "$1" ] || echo "$1"
}

i=0
while read -r size opts; do
    for end in "" crash; do
        img="$DIR/$(printf s%02d $i)${end:+j}.img"
        truncate -s "$size" "$img"
        # shellcheck disable=SC2086
        mkfs.ext4 -q -F $opts "$img" >/dev/null 2>&1 || { echo "mkfs.ext4 $opts failed" >&2; rm "$img"; continue; }
        rc=0; script "$end" | "$E4WALK" -w "$img" run - >"$DIR/log" 2>&1 || rc=$?
        # a crash leaves with its own code; a script that failed half way is a seed all the same
        [ -n "$end" ] || [ $rc = 0 ] || { echo "seed $i ($opts): exit code $rc: $(tail -1 "$DIR/log")" >&2; }
    done
    i=$((i + 1))
done <<'O'
3M -b 1024 -N 256 -J size=1 -O ^metadata_csum,^uninit_bg
3M -b 1024 -N 256 -J size=1 -O ^metadata_csum,^uninit_bg,inline_data,ea_inode
3M -b 1024 -N 256 -t ext2
3M -b 1024 -N 256 -J size=1 -t ext3
3M -b 1024 -N 256 -J size=1 -O ^metadata_csum,^uninit_bg,casefold -E encoding=utf8
4M -b 1024 -C 4096 -N 256 -J size=1 -O ^metadata_csum,^uninit_bg,bigalloc
3M -b 1024 -N 256 -J size=1 -O ^metadata_csum,^uninit_bg,quota,project -I 256
3M -b 1024 -N 256 -J size=1 -O ^metadata_csum,^uninit_bg,orphan_file
4M -b 4096 -N 256 -O ^metadata_csum,^uninit_bg,^has_journal
3M -b 1024 -N 256 -J size=1 -O ^metadata_csum,^uninit_bg,^dir_index,^64bit -I 128
3M -b 1024 -N 256 -J size=1 -O metadata_csum,orphan_file,inline_data
3M -b 1024 -N 256 -J size=1 -O metadata_csum_seed,quota,64bit
O
rm -f "$DIR/log"
