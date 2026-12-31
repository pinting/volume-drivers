// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// btrtest.exe uses the features of WinBtrfs that go beyond files, through its control codes (tests
// B4 to B6, B17 to B19 and B46).
//
//     subvol <dir> <name>                creates a subvolume
//     snapshot <subvolume> <dir> <name> [ro]  creates a snapshot of it
//     newsnap <dir> <file> <name>       copies the file to new.bin in dir, and takes a snapshot of dir at once
//     compress <file or dir>             enables compression
//     nocow <dir>                        makes new files in it get written in place, without checksums
//     info <file>                        "INFO subvol=N inode=N size=uncompressed/zlib/lzo/zstd"
//     reflink <from> <to>                clones a file, sharing its extents
//     clonetail <from> <to>              clones to a file that ends within a cluster and extends it, there must be zeroes
//                                        behind the old end; "CLONETAIL whole=N last=N" are the numbers of wrong bytes
//     scrub <letter>                     does a scrub; "SCRUB errors=N recovered=N"
//     balance <letter> [convert to this metadata/data profile, e.g. single, dup or raid1c3]
//     balusage <letter> <from> <to>      balances the chunks with this percentage in use; "BALUSAGE chunks=N"
//     devices <letter>                   "DEVICE id=N size=N max=N disk=N missing=N", and what is allocated on each
//     adddev <letter> <disk number>      adds an empty disk to the filesystem
//     rmdev <letter> <device ID> [stop]  removes a device, or stops doing so immediately; "RMDEV status=N"
//     busy <letter> <device ID>          checks that a device can't be removed during a scrub, and that dismounting ends a
//                                        balance, even if there's an open file
//     resize <letter> <device ID> <size>  resizes a device, with 0 meaning the size of the disk; "RESIZE status=N"
//     flush <letter>                     calls FlushFileBuffers for the volume; "FLUSH error=N"
//     fill <file>                        writes until the volume is full; "FILL bytes=N error=N"
//     stress <subvolume> <dir> <seed> <seconds> [ops]  runs writers and compares the files with a model (B10). Also
//                                        takes snapshots of the subvolume in dir and checks these, and does a balance. No
//                                        operation can take 10 s. "STRESS ops=N ..."; ops limits it to some operations for
//                                        narrowing down a failure, using the letters "wutrdcvfsb" (write, unbuffered,
//                                        truncate, replace, delete, clone, verify, flush, snapshot, balance), and k to
//                                        keep the snapshots
//     fullstress <dir> [half]            writers fill the volume at the same time, twice, and everything written has to
//                                        remain (B10); with half, half of every MiB is zeroes (for a compressed directory)
//     fragcomp <root> flag|prop          fills the volume with 128 KiB files and deletes every other one, so that the free
//                                        space is in pieces of 128 KiB. Then writes compressible data to <root>\packed, in
//                                        unbuffered writes of 4 MiB. With flag it's compressed because of the COMPRESS flag
//                                        and the zstd property. With prop there's only the property, and the first 128 KiB
//                                        of the file can't be compressed. Reads it again; "FRAGCOMP written=N ..."
//     symwrite <file>                    turns <file> into a relative symlink to "reparse1", then writes 4096 bytes using
//                                        the same handle (reparse5 in WinBtrfs' own tests); "SYMWRITE ..."
//     rpointers <file>                   checks that FSCTL_GET_RETRIEVAL_POINTERS returns the same runs all at once and two
//                                        at a time, in order and up to the end of the file; "RPOINTERS runs=N"
//     changing <file>                    does an uncached write from a buffer that another thread is changing, then reads
//                                        the file; "CHANGING write_errors=N unreadable=N"
//     unaligned <file>                   does uncached reads and writes with buffers that start in the middle of a page;
//                                        "UNALIGNED failed=N wrong=N"
//     overlapped <file>                  reads the file with 32 unbuffered requests of 4 KiB at a time, then through the cache,
//                                        and compares the two; "OVERLAPPED pages=N failed=N different=N"
//     unreadable <file>                  does an uncached read of 128 KiB from a file whose data is damaged. The buffer mustn't
//                                        contain anything afterwards that isn't from the file; "UNREADABLE error=N changed=N"
//     reread <file> <times>              does many uncached reads of the file, during which the driver's nonpaged memory
//                                        mustn't grow; "REREAD allocations=N to N"
//     inode <file> <octal mode> <uid> <gid>  sets the attributes that only exist on Linux
//     stream <file or dir> <name> [value]  creates, replaces or deletes a named stream
//     mknod <dir> <name> b|c|p|s [major minor]  creates a block or character device, FIFO or socket (or f for a file, d for
//                                        a directory)
//     byid <dir>                         opens file, dir, chr, blk, fifo, sock and sym in <dir> by ID and renames them
//     mknods <letter> <files>            many threads create files with the same names in <letter>:\mknods, both with mknod
//                                        and normally, while the volume is being flushed. Only one can succeed for each
//                                        name, none in a deleted directory, and the driver has to free them like any other
//                                        file; "MKNODS ..."
//     samenames <dir>                    creates files whose names have the same hash until there's no room for more
//     snapvolume <letter>                checks that a snapshot of the volume's handle, which has no subvolume, is refused
//     oldhandles <letter>                sets attributes using a handle from before the subvolume became read-only, renames
//                                        and deletes a subvolume within a read-only one, sets unknown inode flags, and turns
//                                        the data of a file with two names into a stream; "OLDHANDLES ..." and a line for
//                                        each failure
//     oldmount <letter>                  dismounts the volume while files are open. Handles from before can't be used for a
//                                        snapshot, a clone or to send a subvolume afterwards, new ones can. Needs other.bin of 1 MiB
//     usage <letter>                     checks that the parts of the chunks on all disks add up; "USAGE ..."
//     aclagain <file or dir> <SDDL>      sets the ACL like btrfs receive, commits, removes it, and immediately sets it again
//     send <stream> <dir> <subvolume> [parent|- [clone source]...]  sends a read-only subvolume to a file like btrfs send,
//                                        while creating and deleting files in <dir>; "SEND bytes=N reads=N"
//     sendcancel <subvolume> <times>     starts to send it and closes the handle, many times. The subvolume can't be made
//                                        writable while it's being sent, but can be afterwards. The driver's nonpaged memory
//                                        mustn't grow.
//     delsubvol <letter> <rounds>        deletes subvolumes while files in them are open and mapped, carries on using the
//                                        handles, and tries to send and snapshot them, for which <letter>:\keep has to be a
//                                        read-only subvolume; "DELSUBVOL rounds=N free=N to N"
//     commits <letter> <times>           changes a file and commits, many times. The driver's paged memory mustn't grow;
//                                        "COMMITS allocations=N to N"
//     nearfull <letter> <seed> <rounds>  fills the volume, then replaces files with others of the same size, with a commit
//                                        after each. Everything written has to remain; "NEARFULL written=N full=N"
//     samehash <letter> add|change|drop  uses an extent with hundreds of references, of which four have the same hash, in
//                                        <letter>:\many
//     sendbusy <subvolume>               checks that sending it finishes even while all CPUs are busy
//     crowd <subvolume> first|second <pieces> <directories>  makes changes that all have to be sent together: a file made
//                                        of so many cloned pieces, so many directories with a link to the same file that
//                                        get deleted, and names with the same hash
//     longpath <subvolume>               creates a directory with a path that's too long to be sent
//     sendlong <subvolume>               checks that sending it fails because of this
//     overwriting <file> <seconds>       threads overwrite the file while others read its extended attributes (B63);
//                                        "OVERWRITING rounds=N queries=N wrong=N"
//     snapcommit <letter> <blocks>       writes every block of a file on its own, takes a snapshot, and does so again; then
//                                        measures the commit (B65), "SNAPCOMMIT plain=seconds shared=seconds"
//     readers <file> <threads> <stop> [written]  makes a file, and reads it past the cache until the file <stop> exists.
//                                        Another thread can write to the file <written> in the meantime.
//     senddismount <letter> <subvolume>  dismounts the volume while sending, which then has to end with an error
//
// Each command prints "<COMMAND>_OK" at the end if it was successful.

#include "btrtest.h"

typedef struct {
    const wchar_t* name;
    int least; // minimum number of arguments
    int (*run)(int argc, wchar_t** argv);
} command;

static const command commands[] = {
    { L"subvol", 2, run_subvol },
    { L"snapshot", 3, run_snapshot },
    { L"newsnap", 3, run_newsnap },
    { L"compress", 1, run_compress },
    { L"nocow", 1, run_nocow },
    { L"info", 1, run_info },
    { L"reflink", 2, run_reflink },
    { L"scrub", 1, run_scrub },
    { L"balance", 1, run_balance },
    { L"balusage", 3, run_balusage },
    { L"devices", 1, run_devices },
    { L"adddev", 2, run_adddev },
    { L"rmdev", 2, run_rmdev },
    { L"busy", 2, run_busy },
    { L"resize", 3, run_resize },
    { L"flush", 1, run_flush },
    { L"fill", 1, run_fill },
    { L"stress", 4, run_stress },
    { L"fragcomp", 2, run_fragcomp },
    { L"clonetail", 2, run_clonetail },
    { L"symwrite", 1, run_symwrite },
    { L"reread", 2, run_reread },
    { L"overlapped", 1, run_overlapped },
    { L"unreadable", 1, run_unreadable },
    { L"rpointers", 1, run_rpointers },
    { L"fullstress", 1, run_fullstress },
    { L"inode", 4, run_inode },
    { L"stream", 2, run_stream },
    { L"mknod", 3, run_mknod },
    { L"byid", 1, run_byid },
    { L"mknods", 2, run_mknods },
    { L"snapvolume", 1, run_snapvolume },
    { L"oldhandles", 1, run_oldhandles },
    { L"oldmount", 1, run_oldmount },
    { L"usage", 1, run_usage },
    { L"aclagain", 2, run_aclagain },
    { L"streams", 1, run_streams },
    { L"streamsagain", 1, run_streamsagain },
    { L"send", 3, run_send },
    { L"sendcancel", 2, run_sendcancel },
    { L"senddismount", 2, run_senddismount },
    { L"sendbusy", 1, run_sendbusy },
    { L"sendclose", 3, run_sendclose },
    { L"delsubvol", 2, run_delsubvol },
    { L"samehash", 2, run_samehash },
    { L"samenames", 1, run_samenames },
    { L"commits", 2, run_commits },
    { L"nearfull", 3, run_nearfull },
    { L"changing", 1, run_changing },
    { L"unaligned", 1, run_unaligned },
    { L"crowd", 4, run_crowd },
    { L"longpath", 1, run_longpath },
    { L"sendlong", 1, run_sendlong },
    { L"overwriting", 2, run_overwriting },
    { L"snapcommit", 2, run_snapcommit },
    { L"readers", 3, run_readers },
};

int wmain(int argc, wchar_t** argv) {
    for (size_t i = 0; argc > 1 && i < ARRAYSIZE(commands); i++) {
        if (!wcscmp(argv[1], commands[i].name) && argc - 2 >= commands[i].least)
            return commands[i].run(argc - 2, argv + 2);
    }

    fprintf(stderr, "usage: see btrtest/main.c\n");

    return 1;
}
