# Install layout

## The home

`~/.legatus`, or the absolute folder `LEGATUS_HOME` names.

| Path | Holds | Removed by uninstall |
|---|---|---|
| `bin/lgs` | The program | yes |
| `bin/<name>` | One launcher per program: a shell script that sets the tool's home (Forma's also Planar's and Centurion's; Forma's and Planar's also name the install's Centurion and Planar Explorer as installed defaults, which their settings override; Planar Explorer's names the programs it runs) and runs the program of the current release | yes, if unchanged |
| `share/<name>/` | Copies of the components' `share/` entries, such as Centurion's plugin, and Legatus's workflows, its [plugin](../plugins/legatus/README.md) and the licences of the third-party code in `lgs` | yes |
| `current` | Link to `versions/<release>` | yes |
| `versions/` | The current release and the one before it, so going back needs no download | yes |
| `manifest.json` | What is installed: release, source, components, checksums | yes |
| `config.toml` | What you set for `lgs` itself ([settings](settings.md)) | **no** |
| `run/` | Control sockets of running viewers | yes |
| `work/` | Which run does which piece of work, and under `work/builds/` the worktrees of builds that are under way or were cut off ([running work](running.md)) | yes |
| `.lock` | Held by install, update and uninstall | yes |
| `.switch.json` | What a switch may put in `bin/` and `share/`; there only while one runs, or after one was killed | yes |
| `forma/`, `planar/`, `centurion/` | Each tool's home: data and settings | **no** |
| `centurion-import.json` | What was decided about an install under `~/.centurion` | **no** |

`centurion/config.toml` is written once, when it is missing.

## Legatus's plugin

An install holds the [Legatus plugin](../plugins/legatus/README.md) for Claude
Code and Codex in `share/legatus`, the folder a marketplace is registered with.
`lgs` copies the files and changes no host's settings: the `install` or `update`
that brings the plugin prints the commands that load it, for the hosts it finds
on `PATH` (both when it finds none), and one that brings another version of it
prints the commands that take it over. `uninstall` removes the files; remove
the plugin from a host with that host's own command.

## Workflow folders

`install` writes tables of its own into Centurion's `config.toml`: the folders
of workflows, and [what some workflows may be granted](#what-an-install-lists-as-allowed).

Centurion reads workflows from the folders its `config.toml` lists
([workflow folders](https://github.com/locusipse/centurion/blob/main/docs/guides/workflow-folders.md)).
`install` and `update` keep one table for each of Forma, Planar and Legatus
whose release holds `share/<tool>/workflows/workflows.json`:

```toml
# Written by lgs: the workflows of legatus. lgs keeps this table.
[workflow_folder."lgs-legatus"]
path = "/home/me/.legatus/share/legatus/workflows"
```

- Forma also writes workflows into its own home. When `forma workflows` wrote
  that folder, `install` lists it too, as `[workflow_folder."lgs-forma-home"]`,
  unless a table of yours lists it already.
- The path is the same for every release, so only the set of tables changes
  with a release. A release without a folder for a tool removes its table.
- Only these tables, headed `lgs-…`, are written or removed. Every other byte of
  the file stays, including the settings brought from `~/.centurion`.
- A new table goes at the end of the file. A failed install puts back the
  tables it changed, and only those: what was written into the file meanwhile
  stays. `uninstall` removes the tables.
- `lgs` holds the [lock of the settings folder](contracts.md#centurion) while
  it writes the file, so it waits for another program that writes it, and says
  so when the wait lasts more than a second. A table the undo of a failed
  install cannot put back is named.
- A table is left alone, and reported, when it holds a key `lgs` did not
  write, when `workflow_folder` is written as anything but
  `[workflow_folder."<name>"]` tables, or when the home's path holds a quote
  or a backslash.

Legatus's folder is [workflows/](../workflows) of this repository, released as
the `legatus` archive without the evals and the rehearsals. Its bundles name no
path: each start says which program is `lgs` and which folder it runs in, and
Centurion fills the grants from that.

## What an install lists as allowed

Centurion lets a run work in a folder, or run a program, only when its
`config.toml` lists it **for that exact workflow**; a start that needs another
waits until you approve it at a terminal. An entry names a workflow, its
version, the digest of its manifest and own files, and, when it starts other
workflows, one digest over all of them. An install lists the workflows of its
release that `lgs` and `forma` start themselves:

| Workflows | Folder | Program |
|---|---|---|
| `legatus/assess`, `build` | `work/` | `bin/lgs` |
| `forma/catch-up`, `extract`, `intake`, `onboard`, `queue`, `repair` | `forma/`, Forma's home | `bin/forma` |

```toml
# Written by lgs: the folder its workflows run in. lgs keeps this table.
[grant_folder."lgs-2027.2.0 legatus/build folder"]
path = "/home/me/.legatus/work"
workflow = "legatus/build@10"
digest = "<64 hex digits>"
children = "<64 hex digits>"
```

- **What these entries allow** is those workflows, as released. A workflow of
  yours that needs `work/` and `bin/lgs` gets nothing from them and asks, and so
  does one of the release that you changed. `bin/lgs` can run any command, so
  approve it for a workflow with the same care as a program you run yourself.
- The workflows that one of them starts, such as `legatus/review` in a build,
  are covered by its `children`. Started by itself, such a workflow asks.
- The digests are Centurion's (`centurion workflow digest`), taken from the
  checked copy of the release in `versions/`, not from `share/`. Forma's
  workflows are written with this machine's paths, so `install` runs
  `forma workflows --json`, which gives each file's SHA-256, copies the files
  into a private folder, compares them with those sums and takes the digests
  from that copy. A workflow with another byte or another file is allowed
  nothing, and so are all of them with a Forma that gives no sums; the install
  says so.
- Where a digest cannot be read, the install goes on and says so, that workflow
  asks, and `lgs check` names the missing table.
- Only tables labelled `lgs-<release> <workflow> folder` or `… program` are
  changed or removed; any other label is yours, whatever it starts with.
- The entries of the release before stay, as its files do, so that its open
  runs are not asked again. Older ones go, and `uninstall` removes all.
- Each path is written as it resolves, without links. When the home is moved
  behind another link, `lgs check` says so and `lgs install` writes it anew.
- `lgs centurion grant list` shows the list, and `lgs centurion grant remove <label>`
  takes an entry back; `install` writes these again.

### What you approved, after an update

When the release changes, `lgs` has Centurion carry over what you approved for
a workflow of Legatus or Forma, to the workflow of the same name of the new
release, for the same folder and program (`centurion grant carry`). `lgs`
writes no approval of yours itself. It does this once: a repeated install does
not bring back what you removed. What cannot be carried over is asked again. From
a release whose Centurion keeps no approvals there is none to carry, and nothing
is said.

Going back to 2027.1.1 leaves in `centurion/config.toml` the approval tables of
the newer release (`[grant_folder."lgs-…"]`, `[grant_program."lgs-…"]` and your
own), which the older Centurion ignores. That release keeps no table of Forma's
folder and its Centurion cannot read the newer workflows there, so `lgs` removes
its own table, `[workflow_folder."lgs-forma-home"]`: once the older release is
installed, or, with no database to put back, just after it has replaced itself,
since it does not wait for the older `lgs` then. If that install fails or is cut
off, `lgs update` or `lgs install` writes the table again. A table of yours
stays. What you approved is not carried from 2027.1.1 to a
release after the one you left: its workflows ask again.

## The bundles' versions

Centurion freezes what it installed under a name and version, so a changed
workflow has a new `version` in its `bundle.json`
([internal/workflows](../internal/workflows) checks it). Two homes that share
one Centurion database would write different files under one version, and the
second is refused. Forma's and Planar's releases hold no folder yet.

## What an install does

1. Takes the lock and removes what an interrupted run left. A `share/` or
   `versions/` that is a link or a file stops it here: nothing behind a link
   is replaced or removed.
2. Reads `release.txt`, checks it against `SHA256SUMS`, and checks the
   release's `lgs`. An installed `lgs` that differs is replaced first and
   runs the rest. A failure after that leaves the new `lgs` with the old
   tools. Going back with [a backup to put back](#the-database-and-going-back),
   the older `lgs` is run from a file beside `bin/`, and `bin/lgs` changes
   only with the switch.
3. Downloads, verifies and unpacks every archive, and checks every name it
   will write in `bin/` and `share/`. A file it did not write is never
   replaced.
4. Has Centurion back up its database when the release needs it, or checks
   that the backup to put back is there ([below](#the-database-and-going-back)).
5. Switches `current`, the launchers, `share/` and `manifest.json`. If a step
   fails, all of them are put back. If the run is killed, `.switch.json` lets
   the next one take over what was placed and finish.
6. Going back, has Centurion put the backup in place.

## Updating

`lgs update` moves every component together, so Centurion, Forma and `lgs`
stay of one release. It stops the daemon only to
[back up the database](#the-database-and-going-back). An install of the same
release stops none: a Centurion daemon that is running goes
on as the earlier one, and `lgs` says to run `lgs stop centurion`, after an
update and before it starts anything. A run that is open is still joined.
`lgs stop centurion` refuses while a run is unfinished: answer it first with
`lgs follow <run>`, or stop the daemon anyway with `lgs centurion serve stop`,
and the run goes on under the next daemon. A model turn under way is then lost
and still paid: waiting for the run to end is the safe way.

The workflows of `lgs` and Forma are in the manifest form of the Centurion
after 0.4.0. A component updated on its own leaves a mix, which `lgs` refuses
before anything is paid, in either order:

| Updated | Not updated | What happens |
|---|---|---|
| Centurion and `lgs` | Forma | a short name of a command that Forma lacks stops before anything is made: run `lgs update` |
| Forma and `lgs` | Centurion | whatever runs a workflow stops before it starts it: run `lgs update` |

### Workflows that would stop

Before an update or a going back to a release with another Centurion changes
anything, and before an install over a database that `uninstall` kept, `lgs`
downloads that release's Centurion and has it run
`workflow check --installed --configured`, which reads the workflows of the
folders `config.toml` lists and those of the database, and changes nothing
([what it says](https://github.com/locusipse/centurion/blob/main/docs/guides/tool-changes.md)).

Centurion decides what has to be asked and words it: `lgs` prints its lines and
obeys them. It asks when something that changed since the version that used your
database last could affect a workflow of yours, or when what that workflow uses
or what the database holds cannot be read. Other lines are printed and nothing is
asked. An answer that is not whole, or no check at all, such as with a Centurion
that has none, is asked about too.

At a terminal `lgs` asks whether to go on, and the question says what going on
does to the database; Ctrl-C is a no. Without one it
changes nothing and exits with 1, unless `--go-on` is given or `LGS_GO_ON=1` is
set. From an `lgs` of 2027.1.1 or earlier, which knows no such flag, run the
same command with `LGS_GO_ON=1` before it, as the message says. The person can
always go on.

The workflows of `lgs`, Forma and Planar that the update replaces are no reason
to ask; runs that wait on their old form are named. In the database they are
those whose digest `lgs` recorded or finds in what is installed, not those with
a like name. A Centurion before 0.5.0 stored no digest: then the name and
version that a shipped workflow has are taken for it, and `lgs` says which.
Forma's folder is read as it stands and is not written before your answer; a
workflow of another name that you added there counts as yours.

## The database and going back

An older Centurion refuses a database that a newer one has opened, and a newer
one may change what is stored without changing its schema. Centurion backs up
and restores its own database
([how](https://github.com/locusipse/centurion/blob/main/docs/guides/copy-and-restore.md));
`lgs` calls it at the right moment. Before an update to another Centurion than
the one that last used the database, `lgs` stops the daemon and has the new
Centurion run `db backup`. That also holds for an install after `uninstall`,
which keeps the data. The backups are in `centurion/data/backups/`, and `lgs`
keeps no copy or note of its own.

- A new Centurion reads nothing of an earlier one's database until it has
  written to it: a command that only lists runs refuses. So after an update
  that made a backup, `lgs` has the new Centurion bring the database up to date
  (`db migrate`). That starts no daemon and no run. The update ends by naming
  the runs that have not ended; they go on when a daemon next starts, such as
  with `lgs follow <run>`, and not before a store that
  [could not be joined](#check) is. If the database cannot be opened, the update says
  where the backup is and how to go back, and `lgs update` run again tries
  again. That also holds when it was cut off after Centurion had written its
  version: `db status` still names what is to be applied, and `lgs check` says
  so.
- A daemon that was running is stopped for the update and not started again,
  which the update says.
- Before it downloads the tools, `lgs` asks whether the daemon is at work, and
  then changes nothing; this is for a release with another Centurion. An update
  that stops later, such as at a backup that cannot be made, may leave the new
  `lgs` with the old tools ([what `check` does then](#check)).
- The daemon is stopped only when it is not at work. Runs that wait, such as at
  an approval, are in the database and stay. While Centurion is at work, or
  when the backup cannot be made, such as for want of disk space, the update
  stops and the databases and the installed release stay as they were, but for
  [a moved store that was joined](#check) just before: that does no harm, is not
  undone and is said.
- **Going back** (`lgs update --release <name>`) to a release with the same
  Centurion keeps the database as it is. To one with an older Centurion, `lgs`
  asks `db restore --check` for a backup of that version, says when it was made
  and what going back to it means before it asks anything, installs the release
  and then has the newer Centurion restore that very backup. What stood is set
  aside by Centurion, and `lgs` names the folder. If the release's own `lgs` is
  older, this `lgs` waits for it and puts the database back afterwards, also
  when a signal such as Ctrl-C arrives meanwhile.
- **Without a backup of that version**, or with a **damaged database**, nothing
  is changed. `lgs` says why and prints the commands that stop the daemon and
  move the database aside, to go on with an empty one.
- What was run since the backup is not shown in the older release. A run that
  was open at the backup is open again there, also one that has ended since:
  look at what it did before you answer it, or it may do it again.
- If putting a backup back is cut off or fails, `lgs check` says so, and the
  same command run again ends it; an `lgs update` to the newer release instead
  puts back what stood. If going back to a release with an older `lgs` is cut
  off after that release is installed, its `lgs` knows nothing of the database:
  run `lgs update`, then go back again.
- A release whose Centurion has no `db` commands cannot look at the database.
  An install of it after `uninstall` says so and leaves the database as it is.
- `CENTURION_DATABASE` and `CENTURION_STORE`, when set, say which files these
  are.

### Taking up what was set aside

A folder of `centurion/data/backups/` that a restore set aside holds
`engine.db` and `store.db` as they were. Only the Centurion that wrote them, or
a newer one, opens them, so go forward first (`lgs update`). Then look at a
copy of the folder, which leaves the kept one and your own database as they
are:

```sh
cp -R ~/.legatus/centurion/data/backups/centurion.db/<folder> ~/set-aside
export CENTURION_DATABASE=~/set-aside/engine.db CENTURION_STORE=~/set-aside/store.db
centurion --daemon never run list --all
centurion --daemon never run show <run>
centurion --daemon never run history <run>
unset CENTURION_DATABASE CENTURION_STORE
```

Keep `--daemon never`: a daemon would take up the open runs of the copy, and
they would act again.

## check

Verifies every file of the unpacked release by checksum, the launchers,
`share/`, `bin/lgs` and the three homes, and runs `forma --version`,
`planar --version` and `centurion version`. It reports a workflow folder whose
table is missing or points elsewhere, a [grant](#what-an-install-lists-as-allowed)
of its own that is missing or is not of the installed release, and, from `centurion workflow list
--json`, a problem of a workflow or folder `lgs` listed. A problem in another
folder is printed and is not a broken install. `centuriond` and the two web pages are
not run. A release source it cannot reach is reported and is not an error.

`check` also says when Centurion's daemon cannot start because the store
belongs to another engine database, which happens to a copied pair of
databases. Where the installed Centurion has `db rejoin`, every install and
update joins the store to the database beside it; when Centurion refuses, the
install still ends well and says why. An update to another Centurion joins it
before the backup, so that the backup says which Centurion used the database
and going back can use it; so does an install of the same release. Where that
is refused, it says before the backup that `lgs` will not go back to the
earlier release, and after the update where the backup lies; the way on is to
settle the two homes as printed. For runs that are open in the old home too,
and for a program that holds the old database, `lgs` words the way out itself:
the old home is reached with its own program alone, as the new one would bring
its database up to date. A run that is open in both is cancelled in the new
home; it can still be finished in the old one. A run that is unfinished here
may have been finished elsewhere, in the old home or a copy of it, and would
then act again. A run that the other database holds too is a refusal. With any
other unfinished run, whether nothing is at the other database's path or a
database there does not hold it, `lgs` asks before it joins: it names the runs
with the commands that show and cancel them, which work while the store is not
joined, and asks whether to keep them. Only a line of `y` or `yes` typed at
the terminal after the question joins, and only for the runs shown; `--go-on`
does not answer it. With no terminal, no answer or a no, nothing is joined, no
daemon starts, the update goes on as after a refused join, and `check` does
not call the setup sound. Cancel the runs that must not go on and run `lgs
update` again, or run it again and answer yes. Until they are joined, do not
run anything with `--local` on this database with an older Centurion, which
would carry these runs out; the release's Centurion refuses that, unless
`CENTURION_STORE` names another store. A store that is missing or names no
database has no join to hold: `lgs` warns of the same and prints the same
commands. With an older Centurion nothing mends it. `check` does not try
whether the daemon starts for any other reason: Centurion has no command that
says so without starting one.

In a setup that was moved, a second database is one the move recorded, or one
in the home's `centurion` folder whose store beside it names its place in the
old home, or this one once it is joined. Any other, such as a copy you made
there, is left alone: `update` and `check` say so in one line where its store
names another database or Centurion cannot be asked about it. Backups, eval
databases and links are passed over. Every update joins a second database by
the same rules, and `check` is not sound until it is joined, or while a folder
there, or the record of the move, cannot be read. Only the configured database
is backed up and brought up to date: for a second one the commands are printed
when it is joined, and at every update while it is behind. An older Centurion
cannot open a database that a newer one has brought up to date, so before
going back to an earlier release, put that backup back with the newer one.

After an update or a going back that replaced only `lgs`, `check` verifies the
release's files, `share/`, `bin/lgs` and the homes, but not the launchers'
contents, the workflow tables or the grants, and runs no tool: that `lgs` words
them otherwise. It says so, names `lgs update` and does not call the install sound.
It exits with 0 if what it did check is in order, as after any update that
failed, since 1 means a broken install; a script that needs the whole install
checked runs `lgs update` first.

## uninstall

Asks this install's Centurion daemon to stop (`serve stop`, whether or not it
is working), then removes the programs. Running viewers stop when idle. A
`share/` that is a link is left alone.

## Releases and tokens

`install`, `update` and `check` read releases from the folder or repository
recorded in `manifest.json`. `install --from-dir` names another folder, and
`LEGATUS_REPO` another repository; the next install or update records it. To
go from a folder back to the published releases, run `install.sh` again or
`LEGATUS_REPO=locusipse/legatus lgs install`. A token is taken from `GH_TOKEN`, `GITHUB_TOKEN` or
`gh auth token`, and is not stored. `install.sh` downloads a private
repository's files only with `gh`.
