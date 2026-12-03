# macfit History

> One section per release, newest first: what the release added, changed, removed, or deferred in the product, its design, and its code, and why. Governance, toolchain, and release mechanics stay in `CHANGELOG.md` and git. Settled design is in `arch.md`. Search it to learn why a release changed the product.

## v1.15.1

Changed:
- macfit uses gkit v0.101.2, which escapes `%` and `@` in each target and host of a merge conflict key.
- merge keys write `%` as `%25` and `@` as `%40` inside TARGET and HOST, so each entry has its own key.
- Keys with no `%` or `@`, such as `TARGET@global`, stay the same.

Decisions:
- The Director chose direct handling with no acceptance criteria document.

## v1.15.0

Added:
- `merge COPY` takes in the saves a sync conflict copy holds since the newest save both share.
- A conflict stops the merge until `-k 'KEY=this'` or `-k 'KEY=other'` picks a side; the merge is then one save.
- Conflict keys are `TARGET@HOST`, or `TARGET@global` for a global entry.

Changed:
- macfit uses gkit v0.101.1, so a Mac whose save came back through a merge shows `in store`, not `lost`.
- The split warning names `run macfit merge 'COPY'` while the copy holds saves the store lacks.
- Once the copy holds nothing the store lacks, the warning only says to move it aside.
- The host name `global` is reserved: `add` and `set` refuse `-H global`,
  and `rm`, `cat`, `log`, `restore`, and `purge` read it as the global entry.

Decisions:
- `merge` matches attune's `merge COPY`, so both tools follow one model.
- `merge` changes only the store, never the live files or the copy.
- `merge` passes through the approval step with no prompt, like `restore`.
- The Director reserved `global` instead of a new key encoding, which also settles `set -F global`.
- The Director held `merge` until gkit fixed the last-save check for merged saves.

Risks:
- A copy that split before the store's `history start` save cannot merge; `merge` refuses and saves nothing.

## v1.14.0

Added:
- `log` lists the store's saves, newest first, with Mac, user, command, and message.
- `show SAVE` prints what one save changed; `-V` adds a unified diff for each content change.
- `restore SAVE TARGET...` returns entries in the store to a recorded save; `pull` still writes the files.
- `purge TARGET` erases every stored version of a removed entry, such as a leaked secret.
- Every command that saves the store takes `-m, --message TEXT` to record why.
- The conflict-copy warning names the shared save and how many saves only each side holds; `st` lists them.

Changed:
- macfit uses gkit v0.101.0; the first save moves the store to lockbox schema 5.
- `set` takes its mode as `-M, --mode`; it refuses an octal `-m` value, so an old script fails, not mislabels.
- `rm` keeps the entry and its versions, so `restore` can bring it back.
- The save log keeps every save, not the newest 100, because history needs every parent link.
- The first changing command on a store without history writes a `history start` save first.
  It runs only after the command's checks and approval pass, so a refused command writes nothing.

Deferred:
- A `merge` command for diverged store copies, to its own change.
- A Touch ID check in the approval step, until gkit's nod approver and `approval` package exist.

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

Changed:
- `st` shows the update result when the proxy check succeeds but the cache write fails.
- `st` shows `unknown (ERROR)` only when the proxy check itself fails.

Decisions:
- The Director chose direct handling with no acceptance criteria document.

Risks:
- A failed cache write now goes unreported, so every `st` asks the proxy until the write succeeds.

## v1.12.0

Changed:
- `st` says `none (vX.Y.Z is the latest, checked TIME)` only when the proxy's latest equals the running version.
- `st` says `none (checked TIME)` when the proxy's latest is older, because the proxy can lag a new tag.
- The update check asks the proxy again after an upgrade, because gkit v0.96.0 keys its cache by the running version.
- `st` keeps a joined update-check error on one line, with `; ` between the errors.

Deferred:
- `st` still shows `unknown` when the proxy request succeeds but the cache write fails. `plan.md` tracks the fix.

Decisions:
- The Director kept the cache-write case out of this release, to keep the change to the display rule.

Risks:
- The first `st` after this upgrade asks the proxy once more, because older caches record no running version.
