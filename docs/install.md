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
the `legatus` archive without the evals and the rehearsals. Centurion grants a program and a
folder by absolute path, so the bundles name them `@LGS@` and `@WORK@`, and
the install writes `bin/lgs` and `work/` of its home there as it unpacks the
release. Every run of an install writes the same files, so nothing is
generated when a command runs.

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
