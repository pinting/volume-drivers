# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Functions for the fetch-*.sh scripts, for downloading files with known hashes.

# Location of the Windows Hardware Lab Kit's packages on Microsoft's server.
HLK=https://download.microsoft.com/download/037e2449-e232-48fa-8d14-2c0929d6134e/KIT_BUNDLE_HLK_MEDIACREATION/Installers

die() {
    echo "$(basename "$0" .sh): $*" >&2
    exit 1
}

# is_pinned FILE SHA256: returns whether the file has this hash.
is_pinned() {
    local file=$1 hash=$2

    [ -f "$file" ] && echo "$hash  $file" | sha256sum -c --quiet - >/dev/null 2>&1
}

# fetch URL FILE SHA256: downloads a file, unless we already have it.
fetch() {
    local url=$1 file=$2 hash=$3

    if is_pinned "$file" "$hash"; then
        return
    fi

    echo "downloading $(basename "$file")"
    curl -fsSL -o "$file.part" "$url"
    mv "$file.part" "$file"
    is_pinned "$file" "$hash" || die "$(basename "$file") doesn't match its pinned hash"
}

# fetch_all URL DIRECTORY HASHES: downloads several files. HASHES is the name of an associative array that
# maps filenames to hashes.
fetch_all() {
    local url=$1 folder=$2 file
    local -n hashes=$3

    for file in "${!hashes[@]}"; do
        fetch "$url/${file// /%20}" "$folder/$file" "${hashes[$file]}"
    done
}

# unpack_msi FILE DIRECTORY: extracts an MSI, whose cabinets have to be in the same directory.
unpack_msi() {
    local file folder=$2

    file=$(realpath "$1")
    mkdir -p "$folder"
    (cd "$folder" && msiextract "$file" >/dev/null)
}
