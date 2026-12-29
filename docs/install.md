# Install layout

## The home

`~/.legatus`, or the absolute folder `LEGATUS_HOME` names.

| Path | Holds | Removed by uninstall |
|---|---|---|
| `bin/lgs` | The program | yes |
| `bin/<name>` | One launcher per program: a shell script that sets the tool's home (Forma's and Planar's also name the install's Centurion and Planar Explorer as installed defaults, which their settings override; Planar Explorer's names the programs it runs) and runs the program of the current release | yes, if unchanged |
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
of workflows, and [what Legatus's workflows may be granted](#what-an-install-lists-as-allowed).

Centurion reads workflows from the folders its `config.toml` lists
([workflow folders](https://github.com/locusipse/centurion/blob/main/docs/guides/workflow-folders.md)).
`install` and `update` keep one table for each of Forma, Planar and Legatus
whose release holds `share/<tool>/workflows/workflows.json`:

```toml
# Written by lgs: the workflows of legatus. lgs keeps this table.
[workflow_folder."lgs-legatus"]
path = "/home/me/.legatus/share/legatus/workflows"
```

- The path is the same for every release, so only the set of tables changes
  with a release. A release without a folder for a tool removes its table.
- Only tables headed `lgs-<tool>` are written or removed. Every other byte of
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
`config.toml` lists it; a start that needs another waits until you approve it
at a terminal. An install whose release has Legatus's workflows lists the two
they name, so that no work of `lgs` asks for them:

```toml
# Written by lgs: the folder its workflows run in. lgs keeps this table.
[grant_folder."lgs-work"]
path = "/home/me/.legatus/work"

# Written by lgs: the program its workflows run. lgs keeps this table.
[grant_program."lgs-program"]
path = "/home/me/.legatus/bin/lgs"
```

- `work/` is where the steps of a run are started. It holds the records of
  which run does which work.
- `bin/lgs` is the only program those workflows run. An update keeps the path,
  so it is not asked about again.
- Each path is written as it resolves, without links. When the home is moved
  behind another link, `lgs check` says so and `lgs install` writes it anew.
- Nothing else is listed. What another workflow needs, Forma's among them,
  Centurion asks you about.
- The two are removed with the workflow tables: by `uninstall`, and by going
  back to a release without them.
- `centurion grant list` shows the list, and `centurion grant remove <label>`
  takes an entry back; `install` writes these two again.

### What listing `lgs` allows

A listed folder holds for all below it. A listed program is not held to that
folder, or to anything: `lgs` runs other commands. So **any installed workflow,
Legatus's or not, whose manifest needs `work/` and `bin/lgs` starts without a
question, and can run**:

- any command line, as you, with `lgs centurion pool run -- <program>`, which
  reads and writes wherever you may, outside `work/` too;
- the tools' own commands, with `lgs centurion ...`, `lgs forma ...`,
  `lgs planar ...` and the rest of `lgs`.

Install a workflow with the same care as a program you run yourself. Removing
the two entries makes Centurion ask again before such a start, Legatus's too.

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
   tools.
3. Downloads, verifies and unpacks every archive, and checks every name it
   will write in `bin/` and `share/`. A file it did not write is never
   replaced.
4. Switches `current`, the launchers, `share/` and `manifest.json`. If a step
   fails, all of them are put back. If the run is killed, `.switch.json` lets
   the next one take over what was placed and finish.

## Updating

`lgs update` moves every component together, so Centurion, Forma and `lgs`
stay of one release. It stops no daemon: a Centurion daemon that is running goes
on as the earlier one, and `lgs` says to run `lgs stop centurion`, after an
update and before it starts anything. A run that is open is still joined.
`lgs stop centurion` refuses while a run is unfinished: answer it first with
`lgs follow <run>`, or stop the daemon anyway with `lgs centurion serve stop`,
and the run goes on under the next daemon.

The workflows of `lgs` and Forma are in the manifest form of the Centurion
after 0.4.0. A component updated on its own leaves a mix, which `lgs` refuses
before anything is paid, in either order:

| Updated | Not updated | What happens |
|---|---|---|
| Centurion and `lgs` | Forma | `lgs .` stops before it proposes projects: run `lgs update` |
| Forma and `lgs` | Centurion | whatever runs a workflow stops before it starts it: run `lgs update` |

## check

Verifies every file of the unpacked release by checksum, the launchers,
`share/`, `bin/lgs` and the three homes, and runs `forma --version`,
`planar --version` and `centurion version`. It reports a workflow folder whose
table is missing or points elsewhere, and, from `centurion workflow list
--json`, a problem of a workflow or folder `lgs` listed. A problem in another
folder is printed and is not a broken install. `centuriond` and the two web pages are
not run. A release source it cannot reach is reported and is not an error.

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
