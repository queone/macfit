# macfit History

> One section per release that made a decision or accepted a risk, newest first, with the reason for each. What a release changed is in `CHANGELOG.md` and git, and settled design is in `arch.md`. Search this file before you ask to reopen a decision.

The full text up to v1.15.1, with the blocks that some bullets here refer to, is in
`git show v1.15.1:./history.md`, run from this folder.

## v1.15.2

Decisions:
- macfit moves from Govna to gavel v0.70.0, because Govna is frozen and gavel replaces it.
- `history.md` keeps only decisions and risks; `git show v1.15.1:./history.md` keeps the full old text.
- A test that changes the working folder, the environment, or gkit's color state runs serial.
  All other tests run in parallel.
- The update-line test sets `HOME` to a temporary folder, so no test reaches this Mac's real home.
- The Director removed Govna's `preserve.txt`, because gavel never replaces `README.md` or `CHANGELOG.md`.
- The Director kept both repeated practice bullets word for word, so the move changes no rule.
- `README.md` says that `./build.sh` installs macfit only from a clean release tag, as gavel does.

Risks:
- The update-line test checks the cache folder `update.CacheDir` derives, not the file `checkUpdate` passes.
  A later change to `checkUpdate` could escape the check.
- A new test that changes shared state needs its own serial mark.
- `./build.sh` now needs Bash 5 and Go, and its first run downloads the pinned gavel build.

## v1.15.1

Decisions:
- The Director chose direct handling with no acceptance criteria document.

## v1.15.0

Decisions:
- `merge` matches attune's `merge COPY`, so both tools follow one model.
- `merge` changes only the store, never the live files or the copy.
- `merge` passes through the approval step with no prompt, like `restore`.
- The Director reserved `global` instead of a new key encoding, which also settles `set -F global`.
- The Director held `merge` until gkit fixed the last-save check for merged saves.

Risks:
- A copy that split before the store's `history start` save cannot merge; `merge` refuses and saves nothing.

## v1.14.0

Decisions:
- `restore` changes only the store, so `pull` stays the only command that writes files to a Mac.
- `purge` refuses a live entry and has no flag to skip its prompt, so an agent cannot purge.
- `restore` and `purge` pass through one approval function, where a later Touch ID check can go.
- The Director kept `-m` for the message, as in git, and moved the mode flag to `-M`.

Risks:
- macfit 1.13.2 or earlier refuses a schema 5 store; upgrade every Mac before any Mac saves with 1.14.0.
- Conflict copies, backups, APFS snapshots, and iCloud versions still hold purged content.
- The split warning loads each conflict copy on every command, which slows commands while large copies remain.

## v1.13.0

Decisions:
- The Director chose direct handling with no acceptance criteria document.

Risks:
- A failed cache write now goes unreported, so every `st` asks the proxy until the write succeeds.

## v1.12.0

Decisions:
- The Director kept the cache-write case out of this release, to keep the change to the display rule.

Risks:
- The first `st` after this upgrade asks the proxy once more, because older caches record no running version.
