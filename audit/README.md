# Code similarity audit

`audit/` checks whether code in `WinLUKS` or `WinExt4` was copied from projects with a stronger or
incompatible licence. It is written in Go and uses Dick Grune's similarity tester `sim_c`
(`audit/bin/sim_c`, BSD-3-Clause, upstream source in `audit/sim/`) to compare them with `WinBtrfs`,
the Linux kernel (including `dm-crypt`) and `cryptsetup`. Findings and their reviews are kept in
`similarities.csv`.

## Reference repositories (`3rd_party/`)

The pipeline clones these into `audit/3rd_party/`, where `3rd_party/.gitignore` keeps them out of git:

- `3rd_party/linux`: the upstream Linux kernel (`GPL-2.0-only`, shallow clone), with `dm-crypt`
  (`drivers/md/dm-crypt.c`), `fs/ext4/`, `fs/jbd2/`, `fs/btrfs/`, `crypto/`, `lib/` and all other
  kernel sources.
- `3rd_party/cryptsetup`: upstream `cryptsetup` (`GPL-2.0-or-later`, shallow clone).

## Findings (`similarities.csv`)

The key of a row in `audit/similarities.csv` is made of three hashes:

1. `similarity_hash`: SHA-256 (hex) of the matched project names, relative file paths, line ranges and
   normalized excerpts of the target's and the reference's source.
2. `target_commit`: the full hash of the target repository's `HEAD` commit.
3. `ref_commit`: the full hash of the reference repository's `HEAD` commit.

If a finding's `(similarity_hash, target_commit, ref_commit)` is in the file already, its row stays as
it is, including the `review` and `okay` columns. New similarities and known ones at a new commit of
the target or the reference are appended with both columns empty.

A reviewer writes the reasons into `review` and sets `okay` to `true` if the similarity is only
boilerplate or can't be copyrighted, `false` if code was copied.

## Usage

```bash
make                # runs the full pipeline (deps + build + ./check --csv similarities.csv)
make pipeline       # alias for the full pipeline (also `make run` / `make audit`)
make deps           # clones Linux kernel (incl. dm-crypt) and cryptsetup into 3rd_party/
make update-deps    # fast-forward pulls latest shallow commits in 3rd_party/
make build          # builds bin/sim_c and ./check
make unreviewed     # lists rows in similarities.csv with an empty review column
make test           # runs Go unit tests
make clean          # removes bin/, ./check and object files
make distclean      # clean + removes cloned 3rd_party/ repositories
```

### Flags of `./check`

- `--csv PATH`: path of the CSV file (default: `similarities.csv`)
- `--no-csv`: don't read or write `similarities.csv`
- `--list-unreviewed`: print all unreviewed rows in `--csv` and exit
- `--fail-on-unreviewed`: exit with status 1 if there are unreviewed rows
- `--jobs N`: how many `sim_c` run at once at most (default: `4`)
- `--target NAME:LIC:PATH` / `--ref NAME:LIC:PATH`: use other projects than the default ones
