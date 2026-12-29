// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4img

// Profile describes one of the images.
type Profile struct {
	Name   string
	Mkfs   []string
	SizeMB int
	Sector int // sector size of the device, with 0 meaning 512
	Source Opts
	// commands for debugfs -w after Mkfs, followed by e2fsck -fyD if Rehash is set
	Debugfs []string
	Rehash  bool
	Fix     bool     // run e2fsck -fy after Mkfs, as mkfs -d gets the quota usage and i_blocks of EA inodes wrong
	Tune    []string // arguments for tune2fs after mkfs
}

// SourceKey returns the name of the source tree needed by a profile. Profiles with the same key
// share the tree.
func (p Profile) SourceKey() string {
	switch {
	case p.Source.Casefold:
		return "cf"
	case p.Source.LongNames > 0:
		return "long"
	case p.Source.BigXattr:
		return "ea"
	}

	return "base"
}

// ListProfiles returns all profiles.
func ListProfiles() []Profile {
	base := Opts{SmallFiles: 600}
	withLong := base
	withLong.LongNames = 3000
	ea := base
	ea.BigXattr = true
	cf := base
	cf.Casefold = true

	return []Profile{
		{Name: "default", SizeMB: 128, Source: base},
		{Name: "4k-sectors", SizeMB: 128, Sector: 4096, Source: base},
		{Name: "1k", Mkfs: []string{"-b", "1024"}, SizeMB: 128, Source: base},
		{Name: "2k", Mkfs: []string{"-b", "2048"}, SizeMB: 128, Source: base},
		{Name: "64k", Mkfs: []string{"-b", "65536"}, SizeMB: 512, Source: base},
		{Name: "inode128", Mkfs: []string{"-I", "128"}, SizeMB: 128, Source: base},
		{Name: "inode1024", Mkfs: []string{"-I", "1024"}, SizeMB: 128, Source: base},
		{Name: "ext2", Mkfs: []string{"-t", "ext2"}, SizeMB: 128, Source: base},
		{Name: "ext2-1k", Mkfs: []string{"-t", "ext2", "-b", "1024"}, SizeMB: 128, Source: base},
		{Name: "ext3", Mkfs: []string{"-t", "ext3"}, SizeMB: 128, Source: base},
		{Name: "32bit-nocsum", Mkfs: []string{"-O", "^64bit,^metadata_csum"}, SizeMB: 128, Source: base},
		{Name: "noflex", Mkfs: []string{"-O", "^flex_bg"}, SizeMB: 128, Source: base},
		{Name: "meta_bg", Mkfs: []string{"-O", "meta_bg,^resize_inode"}, SizeMB: 128, Source: base},
		{Name: "bigalloc", Mkfs: []string{"-O", "bigalloc", "-C", "16384"}, SizeMB: 256, Source: base},
		{Name: "bigalloc1k", Mkfs: []string{"-O", "bigalloc", "-b", "1024", "-C", "8192"}, SizeMB: 64, Source: base},
		{Name: "inline_data", Mkfs: []string{"-O", "inline_data"}, SizeMB: 128, Source: base},
		{Name: "nojournal", Mkfs: []string{"-O", "^has_journal"}, SizeMB: 128, Source: base},
		{Name: "sparse_super2", Mkfs: []string{"-O", "sparse_super2"}, SizeMB: 128, Source: base},
		{Name: "quota", Mkfs: []string{"-O", "quota,project"}, SizeMB: 128, Source: base, Fix: true},
		{Name: "quota-ea", Mkfs: []string{"-O", "quota,project,ea_inode"}, SizeMB: 128, Source: ea, Fix: true},
		{Name: "mmp", Mkfs: []string{"-O", "mmp"}, SizeMB: 128, Source: base},
		{Name: "encrypt-verity", Mkfs: []string{"-O", "encrypt,verity"}, SizeMB: 128, Source: base},
		{Name: "ea_inode", Mkfs: []string{"-O", "ea_inode"}, SizeMB: 128, Source: ea, Fix: true},
		{Name: "htree-1k", Mkfs: []string{"-b", "1024"}, SizeMB: 256, Source: withLong, Rehash: true},
		{Name: "htree-4k", SizeMB: 128, Source: withLong, Rehash: true},
		{Name: "htree-tea-unsigned-nocsum", Mkfs: []string{"-O", "^metadata_csum"}, SizeMB: 128, Source: withLong,
			Tune: []string{"-E", "hash_alg=tea"}, Debugfs: []string{"set_super_value flags 2"}, Rehash: true},
		{Name: "htree-legacy", SizeMB: 128, Source: withLong, Tune: []string{"-E", "hash_alg=legacy"}, Rehash: true},
		{Name: "casefold", Mkfs: []string{"-O", "casefold"}, SizeMB: 128, Source: cf,
			Debugfs: []string{"set_inode_field /cf flags 0x40000000"}, Rehash: true},
		{Name: "casefold-strict", Mkfs: []string{"-O", "casefold", "-E", "encoding_flags=strict"}, SizeMB: 128, Source: cf,
			Debugfs: []string{"set_inode_field /cf flags 0x40000000"}, Rehash: true},
		{Name: "timestamps-devices", SizeMB: 128, Source: base, Debugfs: []string{
			"set_inode_field /a.txt mtime 0x80000000",
			"set_inode_field /a.txt mtime_extra 0x5",
			"set_inode_field /tiny mtime 0xffffffff",
			"set_inode_field /tiny mtime_extra 0x0",
			"set_inode_field /empty mtime 0x7fffffff",
			"set_inode_field /empty mtime_extra 0xfffffffb",
			"mknod null c 1 3",
			"mknod sda b 8 0",
			"mknod bigdev c 300 1000",
		}},
		{Name: "journal-replay", SizeMB: 128, Source: base},
	}
}
