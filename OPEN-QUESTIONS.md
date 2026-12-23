# Open questions

As of 2026-12-23, when testing was paused in the middle of a round. Known limits of the drivers are in
the [README](README.md#limitations).

## To decide

1. **Should WinBtrfs keep a file's cache after its last close?** It writes out and drops the cache at
   every last close, and did so before the fork. A file that was just written is therefore read from
   the disk again: cached sequential reads run at about 0.20 of NTFS' speed (test P2, plain Btrfs).
   It isn't a bug. Keeping the cache would change how long files live, so deleting, dismounting and
   unloading would all have to be tested again. Suggestion: leave it, or try it only after a full
   round has passed.
2. **Is the write limit in WinBtrfs wanted?** On disks set for quick removal, writers now flush every
   16 MiB, because a big copy to a slow USB stick kept other programs waiting for up to 70 seconds.
   That is a change of behaviour more than a plain bug fix. It is listed in WinBtrfs' FIXES.md
   (`c8a5d3a7`). On disks that aren't set for quick removal the wait remains, as it does with NTFS.

## Not explained

3. **Five resets of Windows in the VM** on 2026-12-22, 08:57 to 09:35 UTC, 18 to 90 seconds after a
   boot, with none of our volumes in use. One left a dump (bugcheck 0xA in `KiIsrLinkage`, then a
   double fault in `crashdmp`). The host was short of memory then (800 MB free). 26 restarts to
   reproduce it showed nothing, and it hasn't been seen since. The harness now reports such resets.
   Whether a driver of ours had a part in it is not known.

## Not finished

4. **The test round.** 7 of 17 parts had run in full, and an eighth was stopped with 41 tests passed and none
   failed; no bug of a driver was found in it. Still to run: the rest of plain ext4 under Driver Verifier, the riskiest
   ext4 and LUKS tests once more, NTFS and exFAT, most of Btrfs (power cuts, removal, third-party
   suites, everything on plain Btrfs, Driver Verifier), and both parts with failing allocations.
5. **Two corrected tests haven't run again.** F41 (Btrfs in LUKS) failed because QEMU's USB stick lost
   a request, which Windows repeats after 21 seconds; the test allows for that now. E2 (plain ext4)
   failed to delete a file whose name ends in dots, which `Remove-Item` can't do on NTFS either; it
   uses a `\\?\` path now.
6. **Fuzzing for longer.** `fuzz_json` and `fuzz_header` ran for 25 minutes each without a finding.
   `fuzz_unlock` was stopped halfway when memory ran short, and the other two have only had their
   short run in `make check`. Run them while the VM is off.

## Seen, not changed

7. **Renaming over an empty directory** with POSIX semantics fails in WinBtrfs with "access denied". Judged rare.
8. **exFAT:** Windows' own `exfat.sys` hangs when many threads create, open, empty and close one name
   at once, so test F39 leaves exFAT out. It can also keep WinLUKS from unloading after a disk was
   pulled out.
