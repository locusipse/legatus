# legatus

Legatus puts Forma, Planar and Centurion behind one command, `lgs`: it
installs and updates them, passes commands to them, and lists and stops their
local services. Each tool also installs and runs without it.

## Status

Status (2026-12-29): the commands below are built and tested against fake
tools and local release folders; `.`, `repair`, `catch-up`, `build` and
following have also been tried against built Forma, Planar and Centurion, with a
stand-in for the model. So has the screen `lgs` opens alone. The latest
release is 2027.1.1, which fixes `stop` and the gates on Centurion's page;
what `main` holds beyond it is under "Unreleased" in the
[changelog](CHANGELOG.md) and not released. `.` has run against a real model
a few times. `build` has too: once
on a test design of 12 units, before it reviewed its branch, and three times
on a test project of five units with planted faults, in which it reviewed,
asked, drafted a change and patched a unit. `repair` and `catch-up` never have.
On Linux the install, `check`, the pages and a command in a slot were tried in
Ubuntu 24.04 containers (x86-64 emulated); no `build` has run there.

## Getting started

Run:

```sh
curl -fsSLO https://github.com/locusipse/legatus/releases/latest/download/install.sh
sh install.sh
```

It downloads `lgs`, checks its checksum and runs `lgs install`. Everything
goes into `~/.legatus`, or into the folder `LEGATUS_HOME` names. Add
`--modify-path` to put `~/.legatus/bin` on your `PATH`. Then check the install
and, in a repository or a folder of repositories, start a project:

```sh
~/.legatus/bin/lgs check
~/.legatus/bin/lgs .
```

The install needs `curl` or a signed-in GitHub CLI, and `sha256sum` or
`shasum`. Work also needs:

- `git`, with a name and an email to commit with;
- an agent host, Claude Code or Codex (0.180.0 or later), signed in: `lgs .`,
  `new`, `repair`, `catch-up` and `build` call models, which cost money;
- on Linux, the system's libcurl, 7.85.0 or later with HTTPS, which Centurion
  links.

Platforms: macOS arm64, Linux arm64 and Linux x86-64.

If you have an install under `~/.centurion`, read
[moving from ctrn](docs/moving-from-ctrn.md).

## Commands

| Command | Does |
|---|---|
| `lgs` | On a terminal, opens the screen: projects, work under way, services and the install ([the screen](docs/running.md#the-screen)). Elsewhere, prints help |
| `lgs forma ...`, `lgs planar ...`, `lgs centurion ...` | Runs that tool with everything that follows. Without an install, runs the one on `PATH` |
| `lgs install` | Installs Forma, Planar, Planar Explorer, Centurion and Centurion Explorer at the versions one release names; run again, it repairs |
| `lgs update` | Replaces `lgs`, then the tools. `--release NAME` goes to a named release. [Asks first](docs/install.md#workflows-that-would-stop) when a change could affect a workflow of yours |
| `lgs check` | Verifies the install and says whether another release is available. Changes nothing |
| `lgs uninstall` | Removes the programs and keeps each tool's data and settings |
| `lgs ps` | Lists the running local services |
| `lgs stop [tool]` | Stops the viewers, open or not, and the daemon if it is idle |
| `lgs .` | In a repository, `forma .`; in a folder of repositories, `forma project onboard` ([short names](docs/running.md#short-names-for-formas-commands)) |
| `lgs new [words...]` | `forma project start`: makes a project of this folder from a prompt |
| `lgs repair [project]` | `forma repair`: repairs links that point at nothing. `--all` looks at every project |
| `lgs catch-up [project]` | `forma catch-up`: brings a project's pinned links forward |
| `lgs build [node] [project]` | Builds what of a project's design is not built: plans it, rehearses it, asks you before it starts, commits one unit at a time to a new branch, then has a reviewer that wrote none of it read the branch, patches the units whose code breaks their spec and reviews again, at most twice. What the design has to say is asked in Forma, and the next build first drafts the change that follows from your answer, for you to accept. Runs the evals' commands as you, with no sandbox ([running work](docs/running.md#building-a-design)). A [profile](docs/running.md#the-profile) of each repository, drafted by a model and approved by you, says how long each may take and which are heavy and wait their turn |
| `lgs config list`, `set`, `unset`, `check` | Lists, sets, unsets and checks the settings of `lgs`, Forma and Planar, through the tool that owns each ([settings](docs/settings.md)). The skill `/legatus:settings` of Legatus's [plugin](plugins/legatus/README.md) proposes values for this machine |
| `lgs follow <run>` | Shows work that was started and takes your answers; `--stop` stops it ([running work](docs/running.md)) |

Exit codes of the commands of `lgs` itself: 0 done;
1 failed, a broken or unfinished install, nothing installed for the screen to show, or a
service left running, work that failed or was stopped, or nothing that could be
done now; 2 bad arguments; 3 another run holds the home; 4 a tool is too old; 5
Centurion does not list what the work needs, or cannot list it; 6 Centurion's
daemon does not start or answer; 7 an agent host is missing; 8 only a person at
a terminal may set this; 127 the tool is not installed. A command passed to a
tool exits with the tool's own code.

The short names `lgs .`, `lgs new`, `lgs repair` and `lgs catch-up` end with
Forma's exit status, as Forma is what runs: 0 done or left; 1 failed or
stopped; 2 usage or I/O error; 3 Centurion or Claude Code cannot be used; 4
waits for an answer and there is no terminal. Before Forma runs, `lgs` itself
ends with 2 for an argument it refuses, 4 for a Forma that is too old and 127
for a missing one (1 for `lgs new` and `lgs .` in a repository). So 4 means
either of two things; the message says which. A run that an earlier `lgs`
started ends with the codes of `lgs`, and waits for its answer without a
terminal too ([runs started before the
update](docs/running.md#runs-started-before-the-update)).

`lgs repair --stop`, `lgs catch-up --stop` and `lgs . --stop` also stop a run
that an earlier `lgs` left open.

## Each tool's home

Each tool keeps its data in a folder of the Legatus home: `forma`, `planar`,
`centurion`. The programs in `~/.legatus/bin` set the tool's own setting
(`FORMA_HOME`, `PLANAR_HOME`, `CENTURION_HOME`) and run it, so a tool started
from `PATH` and through `lgs` finds the same home. A value you have set
yourself wins. Forma's program in `bin/` also names the install's
Centurion, which Forma starts for an extraction.

Forma 0.2.0 and Planar up to 0.1.0-native.11 do not read their setting: they
use `~/.forma` and their usual ledger. A Legatus release needs later ones.

## Services

`lgs ps` and `lgs stop` find the Centurion daemon by its own locks and
status command, and the viewers by the control socket their launcher gives
them: `forma serve`, Centurion Explorer and Planar Explorer, which is listed
with its address. A viewer started another way is not seen, `forma explorer`
included. A viewer is stopped even while a window is open on it, and Planar
Explorer ends the Forma viewers it started. `lgs stop planar` stops Planar
Explorer alone.
A daemon that is working, held or has unfinished runs is left running; the
viewers have been stopped by then. No process is ever signalled.

## The web pages

`lgs planar explorer` opens Planar Explorer, a read-only page over the map of
projects, and takes the page's own options, `--port N` and `--no-open`. It
needs a Planar that has the command. The install holds the page and the Node.js
it runs on, so nothing else is needed on `PATH`. The page's own repository is
[planar-explorer](https://github.com/locusipse/planar-explorer).

## Known limits

- `lgs forma explorer` needs a Forma later than 0.2.0: that one and earlier
  open the viewer through `ctrn`. `lgs forma serve DIR` works with any of them.
- Centurion Explorer is started with `~/.legatus/bin/centurion-explorer`; it
  opens no browser.

## Documentation

- [Running the workflows](docs/running.md): repair, catch-up, projects and
  `lgs build`
- [Install layout](docs/install.md): what is on disk, and what protects it
- [Settings](docs/settings.md): `lgs config`
- [The plugin for Claude Code and Codex](plugins/legatus/README.md)
- [Moving from ctrn](docs/moving-from-ctrn.md)
- [Contracts between the tools](docs/contracts.md)
- [Cutting a release](docs/release.md)
- [Changes](CHANGELOG.md)

## Development

Go 1.27, ShellCheck and `python3`. `make check` runs the whole gate. See
[AGENTS.md](AGENTS.md).

## License

[MIT](LICENSE)
