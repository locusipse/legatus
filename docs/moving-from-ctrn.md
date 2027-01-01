# Moving from ctrn

`lgs` replaces `ctrn` and `centurion-update`. It has no alias for either.

## Move

1. Finish or cancel unfinished Centurion runs (`ctrn centurion run list`). The
   copy is refused while any remains, in any database of `~/.centurion`.
2. Run `sh install.sh`. In a terminal it asks whether to copy
   `~/.centurion`. Elsewhere it changes nothing until you pass
   `--copy-from-centurion` or `--fresh`.
3. Check the result: `~/.legatus/bin/lgs check`.
4. Remove the old install's `PATH` line and `~/.local/bin/ctrn`, and add
   `~/.legatus/bin` to `PATH`.
5. Remove any setting of `CENTURION_HOME`, `FORMA_HOME` or `PLANAR_HOME` that
   names the old folders, such as an `export` line in a shell startup file. A
   tool uses the folder its setting names, and `lgs ps` and `lgs stop` look
   only in this install's homes.
6. If you added Centurion's plugin to Claude Code or Codex, its marketplace
   points into `~/.centurion/share/centurion`. Remove that marketplace and add
   it again from the new folder:
   `claude plugin marketplace add ~/.legatus/share/centurion` (or
   `codex plugin marketplace add ...`), then install the plugin from it.
7. When you are satisfied, delete `~/.centurion`. `lgs` never deletes it. Do
   not run `centurion-update --uninstall` after copying unless you mean to
   remove the old programs; it keeps data and settings.

## What the copy does

- Stops the old services with their own commands: viewers over their control
  sockets, the daemon with `serve stop`. A daemon that is working or has
  unfinished runs is not stopped, and nothing is copied.
- Is refused while the old install has unfinished runs, with or without a
  daemon: a run in both installs could be answered in both and act twice. The
  Centurion being installed is asked about every database that would be copied
  (`db rejoin --check`), and the commands of the old install that answer or
  cancel each run are printed. Use those and not the new `centurion` on the old
  folder: it would bring the old database up to date, and the old program could
  not read it again. For a run of a principal other than `local` that waits for
  a person, no command that answers is printed: Centurion answers a gate only
  for a principal that it maps to a person, which `lgs` cannot tell. It can be
  seen and cancelled. When a database cannot be asked about, nothing is
  copied either. A run left in a finished backup
  (`backups/<database>/<number>/`, with its `copy.json`) or in an eval's
  database (with `bundles/eval/` beside it) does not refuse the copy; those are
  named, and copied as they are. A database outside the old install is not asked about. With a
  daemon running, its runs alone are named until it has stopped.
- With a release whose Centurion lacks `db rejoin`, the old `centurion` is
  asked instead, which lists only the runs of the principal `local`, and the
  copy's daemon cannot start.
- Is refused while `CENTURION_DATABASE` names a database of the old install;
  unset it.
- Is refused while `CENTURION_STORE` is set. The copy takes the store from
  beside its database, and new programs would go on writing to the named one.
  Where that is another file, it says where to copy it first, with its `-wal`
  and `-shm` files; any such files that lie at that place are moved away first,
  as one left over would damage the copy.
- Holds the daemon locks while it copies, so none can start.
- Checks there is room.
- Copies data and settings into `~/.legatus/centurion`. In `config.toml`,
  absolute paths into the old folder are rewritten; the rest is kept.
- Follows links that lead out of `~/.centurion`: `config.toml`, `data` and
  databases are copied as files and folders of their own. Other such links
  stay links to the same place, and are named. A link to nothing in place of
  settings or data stops the copy before anything changes.
- Names a `[daemon] database` outside `~/.centurion`: it is not copied or
  checked, and both installs use it. A relative path that leads out is
  refused; write it as an absolute one.
- Runs an integrity check on every copied SQLite database.
- Names a kept link, or a path in `config.toml`, that leads into the old folder
  under another spelling of it, and then does not say that the folder may be
  deleted.
- Joins the copied store to the database at its new place (`db rejoin`), before
  the backup. Later, an update of a moved home whose old folder is gone asks
  before it joins a store with unfinished runs, as they cannot be compared with
  the old ones ([check](install.md#check)).
- Joins every other copied database too, but neither backs it up nor brings it
  up to date: the commands that do are printed.
- Backs up the copied database and brings it up to date with Centurion's own
  commands (`db backup`, `db migrate`), so that its runs can be listed. A
  database outside the old install is left as it is.
- Puts the copy in place with the install. Any failure leaves the old folder
  and the new home as they were; services already stopped start again when
  next used.

A later run does not copy again, and nothing is copied over data already in
`~/.legatus/centurion`. After `--fresh`, `--copy-from-centurion` still copies
while the new home holds no data.

## Not copied

| What | Why |
|---|---|
| `bin/`, `share/`, `current`, `versions/`, `manifest.json`, `tools/`, `commands/`, `run/` | The old programs and their records; move a file of your own out of them before deleting the old folder |
| `ctrn.json` | ctrn's port and project settings; `lgs` has none |
| `forma-projects.json` | ctrn's list of Forma projects; `lgs` keeps none, and prints the `lgs forma project new` command for each repository in it |
| Sockets, daemon locks, SQLite shared-memory files | Made again when needed |

Paths stored **inside** databases are not rewritten and still name the old
folder. `~/.forma` is Forma's own home and is left alone. Centurion's
worktrees and comment drafts under `~/.local/state/centurion` stay where
they are.

## Commands

| Before | Now |
|---|---|
| `ctrn check`, `ctrn update` | `lgs check`, `lgs update` |
| `ctrn centurion ...`, `ctrn cli ...` | `lgs centurion ...` |
| `ctrn forma ...` | `lgs forma ...` |
| `ctrn ps`, `ctrn stop` | `lgs ps`, `lgs stop`. No `--force`: use `lgs centurion serve stop`, which loses a model turn under way |
| `ctrn centurion explorer` | `~/.legatus/bin/centurion-explorer` |
| `ctrn forma explorer` | `lgs forma explorer DIR` with a Forma later than 0.2.0; `lgs forma serve DIR` with any |
| `ctrn forma projects`, `--project` | Run Forma in the project's folder |
| `ctrn install-local` | No equivalent |
