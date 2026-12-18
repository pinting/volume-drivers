# Code Similarity Audit Pipeline

`audit/` is a self-contained license and copied-code audit pipeline built in Go on top of Dick Grune's `sim_c` (Similarity Tester, `audit/bin/sim_c`, BSD-3-Clause, upstream source in `audit/sim/`). It scans target C/C++ projects (`WinLUKS`, `WinExt4`) against stronger or incompatible reference codebases (`WinBtrfs`, the upstream Linux kernel including `dm-crypt`, and `cryptsetup`), and maintains a persistent, hash-keyed CSV review database in `similarities.csv`.

## Third-Party Reference Repositories (`3rd_party/`)

Running the pipeline automatically clones upstream references into `audit/3rd_party/` (whose subfolders are gitignored via `3rd_party/.gitignore`):

- `3rd_party/linux` — Upstream Linux kernel (`GPL-2.0-only`, shallow clone). Includes `dm-crypt` (`drivers/md/dm-crypt.c`), `fs/ext4/`, `fs/jbd2/`, `fs/btrfs/`, `crypto/`, `lib/`, and all other kernel sources.
- `3rd_party/cryptsetup` — Upstream `cryptsetup` (`GPL-2.0-or-later`, shallow clone).

## CSV Database (`similarities.csv`)

Every verified finding is recorded in `audit/similarities.csv` using a **3-hash composite key**:

1. `similarity_hash` — Deterministic SHA-256 hex digest of the matched project names, relative file paths, line ranges, and normalized target/reference source excerpts.
2. `target_commit` — Full Git `HEAD` commit hash of the target repository.
3. `ref_commit` — Full Git `HEAD` commit hash of the reference repository.

**Non-overwriting merge semantics:**
- Whenever a finding with an already-recorded `(similarity_hash, target_commit, ref_commit)` key is encountered again, the existing row in `similarities.csv` (including its `review` and `okay` columns) is preserved untouched and never overwritten.
- Newly discovered similarities (or existing similarities observed under a new target/reference Git commit) are appended with empty `review` and `okay` columns.
- During review, `review` records the audit rationale and `okay` (next to `review`) is set to `true` when the similarity is boilerplate/non-copyrightable only, or `false` when actual code was copied.

## Usage

```bash
make                # runs the full pipeline (deps + build + ./check --csv similarities.csv)
make pipeline       # alias for the full pipeline (also `make run` / `make audit`)
make deps           # clones Linux kernel (incl. dm-crypt) and cryptsetup into 3rd_party/
make update-deps    # fast-forward pulls latest shallow commits in 3rd_party/
make build          # builds bin/sim_c and ./check
make unreviewed     # lists rows in similarities.csv with an empty review column
make test           # runs Go unit tests
make clean          # removes bin/, ./check, and object files
make distclean      # clean + removes cloned 3rd_party/ repositories
```

### Selected CLI Flags (`./check`)

- `--csv PATH` — CSV database path (default: `similarities.csv`)
- `--no-csv` — Run without reading/writing `similarities.csv`
- `--list-unreviewed` — Print all unreviewed rows in `--csv` and exit
- `--fail-on-unreviewed` — Exit with status 1 if any unreviewed rows remain
- `--jobs N` — Maximum concurrent `sim_c` workers (default: `4`)
- `--target NAME:LIC:PATH` / `--ref NAME:LIC:PATH` — Override default projects
