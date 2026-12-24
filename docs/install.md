# Install layout

## The home

`~/.legatus`, or the absolute folder `LEGATUS_HOME` names.

| Path | Holds | Removed by uninstall |
|---|---|---|
| `bin/lgts` | The program | yes |
| `bin/<name>` | One launcher per program: a shell script that sets the tool's home and runs the program of the current release | yes, if unchanged |
| `share/<name>/` | Copies of the components' `share/` entries, such as Centurion's plugin | yes |
| `current` | Link to `versions/<release>` | yes |
| `versions/` | The current release and the one before it, so going back needs no download | yes |
| `manifest.json` | What is installed: release, source, components, checksums | yes |
| `run/` | Control sockets of running viewers | yes |
| `.lock` | Held by install, update and uninstall | yes |
| `.switch.json` | What a switch may put in `bin/` and `share/`; there only while one runs, or after one was killed | yes |
| `forma/`, `planar/`, `centurion/` | Each tool's home: data and settings | **no** |
| `centurion-import.json` | What was decided about an install under `~/.centurion` | **no** |

`centurion/config.toml` is written once, when it is missing.

Nothing writes the list of folders Centurion reads workflows from: Centurion
has no setting for it. It belongs in `makeHomes` in
[internal/install](../internal/install/install.go).

## What an install does

1. Takes the lock and removes what an interrupted run left. A `share/` or
   `versions/` that is a link or a file stops it here: nothing behind a link
   is replaced or removed.
2. Reads `release.txt`, checks it against `SHA256SUMS`, and checks the
   release's `lgts`. An installed `lgts` that differs is replaced first and
   runs the rest. A failure after that leaves the new `lgts` with the old
   tools.
3. Downloads, verifies and unpacks every archive, and checks every name it
   will write in `bin/` and `share/`. A file it did not write is never
   replaced.
4. Switches `current`, the launchers, `share/` and `manifest.json`. If a step
   fails, all of them are put back. If the run is killed, `.switch.json` lets
   the next one take over what was placed and finish.

## check

Verifies every file of the unpacked release by checksum, the launchers,
`share/`, `bin/lgts` and the three homes, and runs `forma --version`,
`planar --version` and `centurion version`. `centuriond` and Explorer are not
run. A release source it cannot reach is reported and is not an error.

## uninstall

Asks this install's Centurion daemon to stop (`serve stop`, whether or not it
is working), then removes the programs. Running viewers stop when idle. A
`share/` that is a link is left alone.

## Releases and tokens

`install`, `update` and `check` read releases from the folder or repository
recorded in `manifest.json`. `install --from-dir` names another folder, and
`LEGATUS_REPO` another repository; the next install or update records it. To
go from a folder back to the published releases, run `install.sh` again or
`LEGATUS_REPO=locusipse/legatus lgts install`. A token is taken from `GH_TOKEN`, `GITHUB_TOKEN` or
`gh auth token`, and is not stored. `install.sh` downloads a private
repository's files only with `gh`.
