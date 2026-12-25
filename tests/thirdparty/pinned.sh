# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi
# Sourced by the fetch-*.sh scripts: downloads that are pinned by their hashes.

die() {
    echo "$(basename "$0" .sh): $*" >&2
    exit 1
}

# is_pinned FILE SHA256
is_pinned() { [ -f "$1" ] && echo "$2  $1" | sha256sum -c --quiet - >/dev/null 2>&1; }

# fetch URL FILE SHA256: downloads it, unless the right one is there
fetch() {
    if ! is_pinned "$2" "$3"; then
        echo "downloading $(basename "$2")"
        curl -fsSL -o "$2.part" "$1"
        mv "$2.part" "$2"
    fi
    is_pinned "$2" "$3" || die "$(basename "$2") doesn't match its pinned hash"
}
