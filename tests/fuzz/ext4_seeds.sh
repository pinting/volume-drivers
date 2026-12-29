#!/usr/bin/env bash
# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Creates the initial images for fuzz_ext4rw. These are small filesystems with many different sets of
# features, containing every type of structure (hash trees, deep extent trees, indirect blocks, extended
# attributes, orphans). Each has been unmounted cleanly and has a full journal.
#
# usage: ext4_seeds.sh DIRECTORY E4WALK

set -euo pipefail

folder="$1"
e4walk="$2"
source="$folder/source"
log="$folder/log"
value="$folder/value"

# Prints the names that fuzz_ext4rw also uses (get_name in ext4rw/operations.c).
print_name() {
    local width=40

    if (($1 % 4 == 3)); then
        width=220
    fi

    printf 'name-%03u-%0*d' "$1" $width 0
}

print_folders() {
    printf '%s\n' "mkdir /d 755" "mkdir /d/e 755" "mkdir /h 755"

    for i in {128..200}; do
        echo "try create /h/$(print_name "$i") 644"
    done
}

print_files() {
    printf '%s\n' "create /a 644" "write /a 0 40 1" "create /file 644" "write /file 0 5000 2"
    printf '%s\n' "symlink /l a" "symlink /slow $(printf 'x%.0s' {1..150})"

    echo "create /frag 644"

    for i in {0..160..2}; do
        echo "try falloc /frag $((i * 1024)) 1024 0"
    done

    printf '%s\n' "create /big 644" "try falloc /big 0 300000 0"
    printf '%s\n' "create /sparse 644" "try write /sparse 70000 10 3" "try write /sparse 3000000 10 3"
}

print_attributes() {
    echo "create /x 644"

    for size in 1 30 400; do
        echo "try setxattr /x user.x$size $size 1"
    done

    printf '%s\n' "create /ea2 644" "try setxattr /ea2 user.x1 3000 1" "try setxattr /ea2 user.x2 30 1"
}

# print_script END: prints the script, with END as the last line
print_script() {
    print_folders
    print_files
    print_attributes

    # leaves an orphan
    printf '%s\n' "link /a /d/n1" "create /n2long 644" "try falloc /n2long 0 90000 0" "hold /n2long" "unlink /n2long"
    printf '%s\n' "create /in 644" "write /in 0 60 5" "commit"

    for i in 1 2 3; do
        printf '%s\n' "create /d/e/n$i 644" "try setxattr /d/e/n$i user.x1 200 1"
    done

    printf '%s\n' "unlink /h/$(print_name 130)" "rename /d/n1 /d/e/file" "trunc /big 5000" "commit"

    if [[ -n "$1" ]]; then
        echo "$1"
    fi
}

# Creates what e4walk can't, i.e. inline files and directories, and xattr values in their own inodes.
make_source() {
    mkdir -p "$source/id/sub"
    echo tiny > "$source/it"
    echo tiny > "$source/id/f"
    ln -s target "$source/id/l"
    seq 1 30 > "$source/ix"
    chmod 755 "$source/id"
    head -c 5000 /dev/zero | tr '\0' v > "$value"
}

print_debugfs_script() {
    case "$1" in
        *casefold*)
            printf '%s\n' "mkdir cf" "set_inode_field cf flags 0x40080000"
            ;;
        *ea_inode*)
            printf '%s\n' "ea_set -f $value ix user.big" "ea_set ix user.small hello" "ea_set it user.i x"
            ;;
        *)
            echo "ea_set it user.i x"
            ;;
    esac
}

# make_image IMAGE SIZE OPTIONS END
make_image() {
    local image="$1" options="$3" code=0

    truncate -s "$2" "$image"

    # shellcheck disable=SC2086
    if ! mkfs.ext4 -q -F $options -d "$source" "$image" > /dev/null 2>&1; then
        echo "mkfs.ext4 $options failed" >&2
        rm "$image"

        return
    fi

    print_debugfs_script "$options" | debugfs -w -f - "$image" > /dev/null 2>&1
    e2fsck -fy "$image" > /dev/null 2>&1 || true # fixes quotas, and block counts that debugfs gets wrong
    print_script "$4" | "$e4walk" -w "$image" run - > "$log" 2>&1 || code=$?

    # the image is still usable as a seed if a script failed halfway
    if [[ $code != 0 ]]; then
        echo "$image ($options): exit code $code: $(tail -1 "$log")" >&2
    fi
}

rm -rf "$folder"
mkdir -p "$folder"
make_source

number=0

while read -r size options; do
    name="$(printf 's%02d' $number)"

    make_image "$folder/$name.img" "$size" "$options" ""
    make_image "$folder/${name}j.img" "$size" "$options" crash
    number=$((number + 1))
done << 'EOF'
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
EOF

rm -rf "$log" "$value" "$source"
