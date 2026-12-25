# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Sourced by the fetch-*.sh scripts: downloads that are pinned by their hashes.

# Where Microsoft has the Windows Hardware Lab Kit's packages.
HLK=https://download.microsoft.com/download/037e2449-e232-48fa-8d14-2c0929d6134e/KIT_BUNDLE_HLK_MEDIACREATION/Installers

die() {
    echo "$(basename "$0" .sh): $*" >&2
    exit 1
}

# is_pinned FILE SHA256
is_pinned() {
    local file=$1 hash=$2

    [ -f "$file" ] && echo "$hash  $file" | sha256sum -c --quiet - >/dev/null 2>&1
}

# fetch URL FILE SHA256: downloads the file, unless the right one is there.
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

# fetch_all URL FOLDER HASHES: downloads the files that are the keys of an associative array, whose values are hashes.
fetch_all() {
    local url=$1 folder=$2 file
    local -n hashes=$3

    for file in "${!hashes[@]}"; do
        fetch "$url/${file// /%20}" "$folder/$file" "${hashes[$file]}"
    done
}

# unpack_msi FILE FOLDER: with its cabinets beside it.
unpack_msi() {
    local file folder=$2

    file=$(realpath "$1")
    mkdir -p "$folder"
    (cd "$folder" && msiextract "$file" >/dev/null)
}
