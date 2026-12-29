// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// btrtest.exe: what WinBtrfs offers beyond files (its control codes; tests B4 to B6 and B17 to B19)
//   subvol <dir> <name>                makes a subvolume
//   snapshot <subvolume> <dir> <name> [ro]  makes a snapshot of it
//   compress <file or dir>             turns compression on
//   nocow <dir>                        files made in it from now on are written in place, without checksums
//   info <file>                        "INFO subvol=N inode=N size=uncompressed/zlib/lzo/zstd"
//   reflink <from> <to>                clones a file (its extents are shared)
//   scrub <letter>                     scrubs; "SCRUB errors=N recovered=N"
//   balance <letter> [convert to this metadata/data profile: single|dup]
//   balusage <letter> <from> <to>      balances the chunks that are so many percent full; "BALUSAGE chunks=N"
//   devices <letter>                   "DEVICE id=N size=N max=N disk=N missing=N", and what is allocated on each
//   adddev <letter> <disk number>      adds an empty disk to the file system
//   rmdev <letter> <device ID> [stop]  removes one, or stops that at once; "RMDEV status=N"
//   busy <letter> <device ID>          the device can't be removed while a scrub is running, and a dismount ends a
//                                      balance, also when a file is still open
//   resize <letter> <device ID> <size>  grows or shrinks one, 0: as far as the disk goes; "RESIZE status=N"
//   flush <letter>                     FlushFileBuffers of the whole volume; "FLUSH error=N"
//   fill <file>                        writes until the volume is full; "FILL bytes=N error=N"
//   stress <subvolume> <dir> <seed> <seconds> [ops]  writers against a model, snapshots of the subvolume (into dir)
//                                      checked against it, a balance on the way, no operation of 10 s (B10); "STRESS ops=N ..."; ops (to
//                                      narrow a failure down): letters of what is done, of "wutrdcvfsb" (write,
//                                      unbuffered, truncate, replace, delete, clone, verify, flush, snapshot, balance);
//                                      k keeps the snapshots
//   fullstress <dir> [half]            writers fill the volume together, twice: what was written stays (B10); half:
//                                      every MiB half zeros (for a compressed directory)
//   fragcomp <root> flag|prop          fills the volume with 128 KiB files and deletes every other one, so the free
//                                      space is in 128 KiB pieces, then writes compressible data in 4 MiB unbuffered
//                                      writes into <root>\packed, compressed by the COMPRESS flag and the zstd property
//                                      (flag) or by the property alone, with the file's first 128 KiB incompressible
//                                      (prop); reads it back; "FRAGCOMP written=N ..."
//   symwrite <file>                    makes <file> a relative symlink to "reparse1", then writes 4096 bytes through
//                                      the same handle (WinBtrfs' test reparse5); "SYMWRITE ..."
//   rpointers <file>                   FSCTL_GET_RETRIEVAL_POINTERS at once and two runs at a time: the same runs, in
//                                      order, up to the end of the file; "RPOINTERS runs=N"
//   changing <file>                    writes a buffer without the cache that another thread changes meanwhile, and reads
//                                      the file; "CHANGING write_errors=N unreadable=N"
//   unaligned <file>                   writes and reads without the cache, with buffers that begin in the middle of a
//                                      page; "UNALIGNED failed=N wrong=N"
//   reread <file> <times>              reads the file without the cache again and again: the driver's nonpaged memory
//                                      must not grow; "REREAD allocations=N to N"
//   inode <file> <octal mode> <uid> <gid>  sets what Linux knows of a file and Windows doesn't
//   stream <file or dir> <name> [value]  makes or replaces a named stream, or deletes it
//   mknod <dir> <name> b|c|p|s [major minor]  makes a block or character device, a FIFO or a socket (or a file: f, or a
//                                      directory: d)
//   byid <dir>                         opens a file, dir, chr, blk, fifo, sock and sym in <dir> by ID and renames them
//   mknods <letter> <files>            many threads make files of the same names in <letter>:\mknods, with this request
//                                      and as usual, while the volume is flushed: each name goes to one of them; none
//                                      is made in a deleted directory; the driver forgets them, as it does other files;
//                                      "MKNODS ..."
//   snapvolume <letter>                asks for a snapshot of the volume's own handle, which has no subvolume: it's
//                                      refused
//   oldhandles <letter>                attributes set through a handle from before the subvolume became read-only, a
//                                      subvolume in a read-only one renamed and deleted, unknown inode flags, a stream
//                                      made of the data of a file with two names; "OLDHANDLES ..." and a line for each
//                                      that is wrong
//   usage <letter>                     the sizes of all disks' parts of the chunks add up; "USAGE ..."
//   aclagain <file or dir> <SDDL>      sets the ACL as btrfs receive does, commits, removes it, and sets it again at
//                                      once
//   send <stream> <dir> <subvolume> [parent|- [clone source]...]  sends a read-only subvolume into a file, as btrfs
//                                      send does, while files are made and deleted in <dir>; "SEND bytes=N reads=N"
//   sendcancel <subvolume> <times>     begins to send it and closes the handle again and again; while it's sent it
//                                      can't be made writable, afterwards it is; the driver's nonpaged memory must not
//                                      grow
//   delsubvol <letter> <rounds>        deletes subvolumes while their files are open and mapped, goes on using the
//                                      handles, and asks for sends and snapshots of them; <letter>:\keep is a read-only
//                                      subvolume for that; "DELSUBVOL rounds=N free=N to N"
//   commits <letter> <times>           changes a file and commits, again and again: the driver's paged memory must not
//                                      grow; "COMMITS allocations=N to N"
//   nearfull <letter> <seed> <rounds>  fills the volume, then replaces files by others of the same size, with a commit
//                                      after each; what was written stays; "NEARFULL written=N full=N"
//   samehash <letter> add|change|drop  an extent with hundreds of references, four of which have the same hash, in <letter>:\many
//   sendbusy <subvolume>               sends it while all processors are busy; the reads come to an end
//   senddismount <letter> <subvolume>  dismounts the volume in the middle of a send, which then ends with an error
// Each ends with "<COMMAND>_OK" if it worked.

#include "btrtest.h"

typedef struct {
    const wchar_t* name;
    int least; // arguments
    int (*run)(int argc, wchar_t** argv);
} command;

static const command commands[] = {
    { L"subvol", 2, run_subvol },
    { L"snapshot", 3, run_snapshot },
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
    { L"symwrite", 1, run_symwrite },
    { L"reread", 2, run_reread },
    { L"rpointers", 1, run_rpointers },
    { L"fullstress", 1, run_fullstress },
    { L"inode", 4, run_inode },
    { L"stream", 2, run_stream },
    { L"mknod", 3, run_mknod },
    { L"byid", 1, run_byid },
    { L"mknods", 2, run_mknods },
    { L"snapvolume", 1, run_snapvolume },
    { L"oldhandles", 1, run_oldhandles },
    { L"usage", 1, run_usage },
    { L"aclagain", 2, run_aclagain },
    { L"streams", 1, run_streams },
    { L"streamsagain", 1, run_streamsagain },
    { L"send", 3, run_send },
    { L"sendcancel", 2, run_sendcancel },
    { L"senddismount", 2, run_senddismount },
    { L"sendbusy", 1, run_sendbusy },
    { L"delsubvol", 2, run_delsubvol },
    { L"samehash", 2, run_samehash },
    { L"commits", 2, run_commits },
    { L"nearfull", 3, run_nearfull },
    { L"changing", 1, run_changing },
    { L"unaligned", 1, run_unaligned },
};

int wmain(int argc, wchar_t** argv) {
    for (size_t i = 0; argc > 1 && i < ARRAYSIZE(commands); i++) {
        if (!wcscmp(argv[1], commands[i].name) && argc - 2 >= commands[i].least)
            return commands[i].run(argc - 2, argv + 2);
    }

    fprintf(stderr, "usage: see btrtest/main.c\n");

    return 1;
}
