# Code similarity audit

`audit/` checks whether code in `WinLUKS` or `WinExt4` was copied from projects with a stronger or
incompatible licence. It compares them with `WinBtrfsFork` (listed as `WinBtrfs`), the Linux kernel and
`cryptsetup`. The comparison is done by Dick Grune's similarity tester `sim_c` (BSD-3-Clause, source in
`audit/sim/`). Findings and their reviews are kept in `similarities.csv`.

## Reference repositories

The pipeline makes shallow clones of these in `audit/3rd_party/`, which git ignores:

- `3rd_party/linux`: the Linux kernel (`GPL-2.0-only`)
- `3rd_party/cryptsetup`: `cryptsetup` (`GPL-2.0-or-later`)

## Findings

Three hashes identify a row in `similarities.csv`:

1. `similarity_hash`: SHA-256 of the project names, file paths, line ranges and normalized source
   excerpts
2. `target_commit`: `HEAD` of the target repository
3. `ref_commit`: `HEAD` of the reference repository

Rows that exist already stay as they are. New findings and known ones at a new commit are appended with
empty `review` and `okay` columns.

A reviewer writes the reasons into `review` and sets `okay` to `false` if code was copied. `true` means
the similarity is only boilerplate or can't be copyrighted. It also stands for code that one
author wrote for several of the drivers under licenses that allow it. Those reviews begin with `OWN_CODE`
and say where the code was first.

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
- `--jobs N`: how many `sim_c` processes run at once (default: `4`)
- `--target NAME:LIC:PATH` / `--ref NAME:LIC:PATH`: compare other projects
