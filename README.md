# macfit
Keep Mac config files in one encrypted store and restore them on any Mac. macOS only.

The store is a single sealed file. By default it lives in `~/.local/share/macfit/`, which stays on one Mac. Point it at a synced folder once with `init -s PATH` and every Mac that sees the folder can open it. A folder inside iCloud Drive, such as `~/Library/Mobile Documents/com~apple~CloudDocs/etc/`, is a good choice; Dropbox, Google Drive, or any other synced folder works the same way.

```text
macfit init -N -s ~/data/etc/macfit.store     # first Mac: create the store and its key, remember the path
macfit add -g ~/.bashrc ~/.profile             # register files for every Mac and capture them
macfit add ~/.ssh/config                      # register a file for this Mac only
macfit                                        # status: store, key, host, entries, conflicts, drift verdict
macfit push                                   # send changed live files into the store
macfit diff                                   # show what differs between the store and this Mac
macfit pull                                   # plan the restore: what would be written, nothing touched
macfit pull -f ~/.bashrc                      # write one file, or all of them with no target
macfit init -s ~/data/etc/macfit.store        # another Mac: unlock with the passphrase, remember the path
macfit render                                 # browse the stored files: a private temp directory, path printed
macfit cat ~/.bashrc | diff - ~/.bashrc       # one stored file on stdout
macfit push -m "shorter prompt"               # record why in the save log
macfit log ~/.bashrc                          # the saves that changed one file, newest first
macfit show 3f9c                              # what one save changed; -V adds the diff
macfit restore 3f9c ~/.bashrc                 # put the store's copy back to that save; pull writes it
```

`push` sends live files up into the store. `pull` brings the store down onto the Mac. The store is the remote, as in git. Every entry belongs to the Mac it was added on unless `-g` made it global; on a Mac, its own entry wins over a global one for the same target.

## Where the store is

Each command finds the store in this order: `-s PATH` on the command line, then `MACFIT_STORE`, then the path that `init -s` remembered in `$XDG_CONFIG_HOME/macfit/store`, then `$XDG_DATA_HOME/macfit/macfit.store`. Only `init` writes the remembered path, and only when it was run with `-s`. `init -N` creates the default folder when needed; for any other location the folder must already exist, so a missing synced folder is never faked.

## What a store holds

The store is a SQLite database sealed inside an authenticated encryption envelope (XChaCha20-Poly1305). It is always encrypted on disk. A command decrypts it into memory, does its work, seals it again, and replaces the file atomically. Nothing but the store file is written. That is what makes a synced folder safe: the sync client only ever sees whole files.

Every registered file is stored as a target template, a file mode, an optional host binding, and every version captured so far. Targets use the directory variables of this machine, so a file at `~/.config/git/config` is stored as `$XDG_CONFIG_HOME/git/config` and lands wherever that variable points on the Mac that pulls it. The variables recognized are `$XDG_CONFIG_HOME`, `$XDG_DATA_HOME`, `$XDG_STATE_HOME`, `$XDG_CACHE_HOME`, `$CLAUDE_CONFIG_DIR`, and `~`, with the standard XDG fallbacks when a variable is unset. `add -l` keeps the path spelled under `~` instead.

The list of files is data inside your store, created by your `add` commands. macfit itself carries no path of yours.

## The key

`init -N` draws a random 256-bit key, saves it in the login keychain through the `security` command, and asks for a recovery passphrase. A copy of the key wrapped with that passphrase (Argon2id, then XChaCha20-Poly1305) sits in the store header. On another Mac that sees the same store file, `init` asks for the passphrase once and saves the key to that Mac's keychain. From then on every command works without a prompt.

`macfit key` maintains that keychain item: `key show` reports the store path, the key id, whether the item exists, and whether it opens the store, without printing the secret; `key restore` puts the key back with the passphrase; `key rm` deletes the item after a `[y/N]` prompt (`-f` skips it); `key passphrase` changes the recovery passphrase.

The key is protected exactly as well as your login keychain: any process running as your user can read it with the same `security` command, without a prompt. iCloud Keychain does not carry it; the passphrase is the cross-Mac path. During `init -N` and `key restore` the key passes to `security` as a command-line argument, so it is visible in the process list for that instant.

If the passphrase or the key ever leaks, create a new store with `init -N -s NEWPATH`, `add` your files again, and delete the old store and its keychain item with `key rm`.

## Daily use

- `macfit add PATH... [-H HOST|-g] [-l]` registers regular files and captures their content, mode, owner, and group. Each entry binds to this Mac's LocalHostName; `-H` binds it to another Mac, `-g` makes it global. A bound entry wins over a global one on its Mac and is ignored elsewhere. The host name `global` is reserved: `add -H global` and `set -H global` refuse it and point at `-g`, while `rm`, `cat`, `log`, `restore`, and `purge` read `-H global` as the global entry, as `set -F global` does.
- `macfit set TARGET [-H HOST|-g] [-M MODE] [-F HOST|global]` changes an existing entry's binding or stored mode without touching its versions. `-M` was `-m` before macfit 1.14.0; `set` refuses a `-m` value of three or four octal digits and points at `-M`, so an old script fails instead of saving a message. It picks the entry the way `rm` does, or the one `-F` names. Four files added without `-g` by mistake are four `set ... -H thismac` commands.
- `macfit push [TARGET...]` captures live files whose content or mode changed as new versions. Older versions stay in the store.
- `macfit pull [TARGET...]` prints the plan and writes nothing: `unchanged`, `would write` for a missing file, `would overwrite` for a differing one, `symlink` for a live symlink. `macfit pull -f` writes the plan, creating parent directories (0700 for a 0600 file, else 0755) and setting the mode; it never writes through a symlink. `-n` is accepted and means the plan, even next to `-f`.
- `macfit diff [TARGET...] [-V]` prints `=` same, `M` differs, `?` live file missing, one line per entry, and exits 1 when anything drifted. `-V` adds a unified diff block, set off by blank lines.
- Colors on a terminal, plain when piped: grey for `=` and `unchanged`, yellow for `M`, `differs`, `would overwrite`, and `missing`, orange for `?`, green for `would write`, `restored`, `added`, `updated`, and `set`, red for `symlink` and `purged`. Inside a diff block the headers are dark grey, unchanged lines grey, and removed and added lines light yellow.
- `macfit ls [-S FIELD]` lists every entry: host (`<global>` for a global one), owner and group as recorded on the Mac that added or last pushed it, mode, last capture time, and target. Rows are sorted by host, global first, then target; `-S target` or `-S captured` (newest first) reorders them. `macfit rm TARGET [-H HOST]` removes one from the store; its versions stay, so `restore` can bring it back and `purge` can erase them.
- `macfit st`, or just `macfit`, prints one status screen: the time of the check (`checked`, so pasted output shows when it was taken), the store path and where it came from, the remembered path, the store file's size, generation, and modification time (to see whether the other Mac's push has arrived), the key id and whether the keychain key opens the store, this Mac's hostname as `-H` sees it, entry counts, sync conflict copies and how each split from the store, this Mac's last save, the macfit version that wrote the store, whether a newer macfit exists, and the drift verdict: green `none`, or red `differs` and `missing` counts. Below a red verdict, st lists each drifted target, missing files first (orange `missing`) and then changed ones (yellow `differs`, which also covers a symlinked or never-stored live path), each group sorted by target. The list stops at 10 lines and then points at `macfit diff` for the rest. `last save here` is green `in store` while the store still holds the last command this Mac saved, red `lost: COMMAND at TIME` when another Mac's copy has replaced it, `none` before this Mac first saves, and `unknown` when the store's save log is too short to tell or the store does not open. Exit 0 with no drift and no lost save, 1 with drift, a lost save, or a store that does not open, so `macfit && echo clean` works. On a terminal the values are dark grey, `store opens` and `last save here` are green or red, and conflict copies are yellow.
- `written by` names the highest macfit version that ever saved the store; every save records its own version unless a newer one is already there, so an older Mac never lowers it. It turns yellow, with the exact `go install github.com/queone/macfit/cmd/macfit@vX.Y.Z` command, when that version is newer than the running macfit, and `ls`, `push`, `pull`, `diff`, `add`, `set`, `rm`, `render`, and `cat` print the same advice as a `warning:` on stderr. It shows `none recorded` until a macfit with this check saves the store.
- `update` comes from asking the Go module proxy for macfit's latest release, at most once a day and once more after an upgrade (2-second timeout, one-hour wait after a failure), with the answer cached in `~/Library/Caches/macfit/update-check`. It turns yellow with the exact `go install ...@vX.Y.Z` command when a newer release exists. Otherwise it says `none (vX.Y.Z is the latest, checked TIME)` when the proxy's latest is the running version, `none (checked TIME)` for any other result with no newer release, `skipped (REASON)`, or `unknown (ERROR)`. Set `NO_UPDATE_CHECK=1` to turn the check off; a `GOPROXY` that starts with `off` or `direct` also skips it. Only `st` checks, macfit never installs itself, and neither line changes the exit code.
- Every command that saves the store adds a row to the save log inside it, which keeps every save with its parent save, Mac, user, command, message, and the state of each entry it changed, and records the save in `$XDG_STATE_HOME/macfit/last-save-KEYID` on this Mac (mode 0600, no file contents). When the store no longer holds that save, `ls`, `push`, `pull`, `diff`, `add`, `set`, `rm`, `render`, and `cat` print `warning: this Mac's last save (COMMAND at TIME) is missing from the store` on stderr and carry on. The warning lasts until this Mac saves again, so re-running the named command clears it.
- `push` and `diff` refuse a live path that has become a symlink, as `pull` does, so a link is never read into the store or compared as if it were the file.
- `macfit render [-o DIR] [-a] [-f]` writes the latest stored copy of every entry into a directory tree shaped like the targets: `~/.bashrc` lands at `any/HOME/.bashrc`, `$XDG_CONFIG_HOME/git/config` at `any/XDG_CONFIG_HOME/git/config`, and an entry bound to `np11` under `np11/`. Files keep their stored mode, directories are 0700, and `MANIFEST.txt` at the top lists every file with its target, host, mode, generation, capture time, and digest. By default the tree goes into a fresh private temp directory whose path is printed; `-o DIR` chooses a place and refuses a non-empty one unless `-f`; `-a` adds every stored version under `versions/`. The copies are plaintext, so delete the directory when done.
- `macfit cat TARGET [-H HOST]` prints one entry's latest stored content to stdout, byte for byte, selecting the entry the way `rm` does.

## History and undo

- Every command that saves the store takes `-m TEXT` (`--message`) to record why: `init -N`, `add`, `rm`, `set`, `push`, `restore`, `purge`, and `key passphrase`. Without it the message is empty.
- `macfit log [TARGET...] [-H HOST]` lists the store's saves, newest first: the first 8 characters of the save id, the local time, the Mac, the user, the command, and the quoted message. With TARGET it lists only the saves that changed that entry, removed entries included.
- `macfit show SAVE [-V]` prints the save's `log` line, then each entry it changed and what changed: `added`, `content`, `mode`, `host`, `owner`, `target`, `removed`, `restored`, or `purged`, or `unchanged` when the command saved the entry as it was. The history starts with a `history start` save, which the first changing command (`add`, `rm`, `set`, `push`, `restore`, or `purge`) writes once its checks pass, just before it changes anything, so a refused command writes nothing; `show` lists every entry in it as `recorded`. `-V` adds a unified diff for each content change; purged content has none.
- SAVE is a save id from `log`, or any prefix of 4 or more characters that names exactly one save.
- `macfit restore SAVE TARGET... [-H HOST]` returns entries in the store to their state as of SAVE: content, mode, binding, owner, and whether they were removed. It changes only the store; run `macfit pull` to see the plan and `macfit pull -f` to write the files. It prefers a live entry for the target, then the newest removed one, and when any target fails it restores none of them.
- `macfit purge TARGET [-H HOST]` erases every stored version of a removed entry for good, such as a leaked secret. It refuses a live entry, so run `macfit rm TARGET` first. It always asks `[y/N]` at a terminal and has no flag to skip the question. Conflict copies, backups, APFS local snapshots, and iCloud file versions still hold the content, and the path and save messages stay in the store.
- `macfit merge COPY [-k KEY=this|other]...` takes into the store the saves a sync conflict copy, such as `macfit 2.store`, holds since the newest save both share. A conflict is an entry both copies changed, in content, mode, host, owner, or target, or an entry from COPY that lands on a target and host a live store entry holds. merge lists each conflict with its key, `TARGET@HOST` or `TARGET@global` for a global entry, with `%` written `%25` and `@` written `%40` inside TARGET and HOST, and saves nothing; repeat `-k 'KEY=this'` or `-k 'KEY=other'` to pick a side for each. An entry both copies changed is keyed by its target and host at the shared save, and the line shows both sides now. The merge is one save and takes `-m`. A purge on either copy wins, so purged content never comes back. merge never changes the live files or COPY: move COPY aside afterwards, then run `macfit pull` to see what changes on this Mac.
- `restore`, `purge`, and `merge` pass through one approval step before they change the store. Today it asks only for a purge; a Touch ID check can go there later.

A TARGET is either the template as `ls` shows it (`$XDG_CONFIG_HOME/git/config`) or the live path.

## Things to know

- Upgrade macfit on every Mac before any Mac saves the store with macfit 1.14.0 or later. That first save moves the store to the history format, and macfit 1.13.2 or earlier then refuses to open it.
- Stores written by macfit 1.x are upgraded in memory when opened (the entries gain owner and group columns) and written back by the next command that saves; until a `push` refreshes them, older entries show `?:?` in `ls`. `pull` always writes files as the current user and never changes ownership.

- Two Macs writing the store close together may produce a sync conflict copy, named `macfit 2.store`, `macfit (1).store`, `macfit-DEVICE.store`, or similar depending on the sync client, and macfit warns when one sits beside the store. While the copy holds saves the store lacks, the warning names the newest save both share, how many saves only each side holds, and `run macfit merge 'COPY'`; `st` lists those saves, up to 10 for each side. Once the copy holds nothing the store lacks, for example after a merge, the warning says only that and to move the copy aside. A Mac whose save came back through a merge shows `last save here` as `in store` again. iCloud Drive can instead keep one Mac's copy and silently drop the other, with no conflict copy; `last save here` then shows `lost` on the Mac whose save was dropped, once its copy of the store catches up. Each Mac holds its own version until iCloud settles, which can take many minutes, so avoid saving from both Macs at once. On one Mac, a stale writer that opened an older generation is refused rather than allowed to overwrite the newer file.
- A synced folder is not end-to-end encrypted unless the provider says so. The store is encrypted before it reaches the folder, so that does not matter for its contents.
- `init` and the `key` prompts need a terminal.
- Files only: no directories, globs, or symlinks. macOS `defaults` settings are a planned addition.

## Usage
Run `macfit -h` for the full help, including commands, options, and the store path order.

## Getting Started
Install the latest release:

```bash
go install github.com/queone/macfit/cmd/macfit@latest
```

Or clone this repository, check out a release tag, and run `./build.sh`, which tests, builds, and installs `macfit`. It
needs Bash 5.0 or later first on `PATH`, such as from `brew install bash`. From any other commit, or with local changes,
the build installs `macfit` into a private folder and prints its path.

## History
macfit lived in [gkit](https://github.com/queone/gkit) through gkit v0.87.0 (macfit v1.8.0), then moved to this repository. Its encrypted store code is gkit's `lockbox` package, which macfit imports.
