// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestChunks(t *testing.T) {
	requireProgs(t)

	for profile, disks := range map[string]int{"dup": 1, "raid1": 2, "raid5": 3} {
		var imgs []string

		for i := range disks {
			imgs = append(imgs, filepath.Join(t.TempDir(), fmt.Sprintf("%s%d.img", profile, i)))
		}

		if err := MkfsArray(imgs, slices.Repeat([]int64{512 << 20}, len(imgs)), "chunks", profile); err != nil {
			t.Fatal(err)
		}

		chunks, err := ReadChunks(imgs...)

		if err != nil {
			t.Fatal(err)
		}

		if len(chunks) < 3 {
			t.Errorf("%s: %d chunks", profile, len(chunks))
		}

		stripes := max(disks, 2)

		for _, k := range chunks {
			if strings.Contains(k.Kind, strings.ToUpper(profile)) && len(k.Stripes) != stripes {
				t.Errorf("%s: a chunk has %d stripes: %+v", profile, len(k.Stripes), k)
			}
		}
	}
}
