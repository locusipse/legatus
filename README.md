# legatus

Legatus puts Forma, Planar and Centurion behind one command, `lgts`: it
installs and updates them, passes commands to them, and lists and stops their
local services. Each tool also installs and runs without it.

Status (2026-12-24): the commands below are built and tested against fake
tools and local release folders; `.`, `repair`, `catch-up`, `handoff` and
following have also been tried against built Forma, Planar and Centurion, with a
stand-in for the model. So has the screen `lgts` opens alone. No release is
published. `.` and `handoff` have run against a real model a few times, `repair`
and `catch-up` never, and nothing has run on Linux.

## Install

The repository is private. Sign in with `gh auth login`, then:

```sh
gh release download -R locusipse/legatus -p install.sh
sh install.sh
```

It downloads `lgts`, checks its checksum and runs `lgts install`. Everything
goes into `~/.legatus`, or into the folder `LEGATUS_HOME` names. Add
`--modify-path` to put `~/.legatus/bin` on your `PATH`.

Platforms: macOS arm64, Linux arm64 and Linux x86-64.

If you have an install under `~/.centurion`, read
[moving from ctrn](docs/moving-from-ctrn.md).

## Commands

| Command | Does |
|---|---|
| `lgts` | On a terminal, opens the screen: projects, work under way, services and the install ([the screen](docs/running.md#the-screen)). Elsewhere, prints help |
| `lgts forma ...`, `lgts planar ...`, `lgts centurion ...` | Runs that tool with everything that follows. Without an install, runs the one on `PATH` |
| `lgts install` | Installs Forma, Planar, Planar Explorer, Centurion and Centurion Explorer at the versions one release names; run again, it repairs |
| `lgts update` | Replaces `lgts`, then the tools. `--release NAME` goes to a named release |
| `lgts check` | Verifies the install and says whether another release is available. Changes nothing |
| `lgts uninstall` | Removes the programs and keeps each tool's data and settings |
| `lgts ps` | Lists the running local services |
| `lgts stop [tool]` | Stops the viewers, open or not, and the daemon if it is idle |
| `lgts .` | In a repository, opens its project as `forma .` does. In a folder of repositories, makes projects of them: a model proposes, you approve ([running work](docs/running.md#projects-from-a-folder-of-repositories)) |
| `lgts repair [project]` | Repairs links that point at nothing: a model proposes, you approve. `--all` looks at every project ([running work](docs/running.md#repairing-a-link)) |
| `lgts catch-up [project]` | Brings a project's pinned links forward, with the fixes it needs, on one approval |
| `lgts handoff <node> [project]` | Hands a green cluster of a project's graph over to be built: plans the builds, tries them against stand-ins, you begin, `forma build` runs ([running work](docs/running.md#handing-a-cluster-over-to-be-built)) |
| `lgts follow <run>` | Shows work that was started and takes your answers; `--stop` stops it ([running work](docs/running.md)) |

Exit codes: 0 done; 1 failed, a broken install,
nothing installed for the screen to show, or a service left running, work that failed or was stopped, or nothing that could
be done now; 2 bad arguments; 3 another run holds the home; 4 a tool is too
old; 5 Centurion does not list what the work needs, or cannot list it; 6 Centurion's daemon does not start or answer; 7 an agent
host is missing; 127 the tool is not installed. A command passed to a tool
exits with the tool's own code.

## Each tool's home

Each tool keeps its data in a folder of the Legatus home: `forma`, `planar`,
`centurion`. The programs in `~/.legatus/bin` set the tool's own setting
(`FORMA_HOME`, `PLANAR_HOME`, `CENTURION_HOME`) and run it, so a tool started
from `PATH` and through `lgts` finds the same home. A value you have set
yourself wins. Forma's program in `bin/` also names the install's
Centurion, which Forma starts for an extraction.

The released Forma and Planar do not read their setting yet, so they still use
`~/.forma` and their usual ledger.

## Services

`lgts ps` and `lgts stop` find the Centurion daemon by its own locks and
status command, and the viewers by the control socket their launcher gives
them: `forma serve`, Centurion Explorer and Planar Explorer, which is listed
with its address. A viewer started another way is not seen, `forma explorer`
included. A viewer is stopped even while a window is open on it, and Planar
Explorer ends the Forma viewers it started. `lgts stop planar` stops Planar
Explorer alone.
A daemon that is working, held or has unfinished runs is left running; the
viewers have been stopped by then. No process is ever signalled.

## The web pages

`lgts planar explorer` opens Planar Explorer, a read-only page over the map of
projects, and takes the page's own options, `--port N` and `--no-open`. It
needs a Planar that has the command. The install holds the page and the Node.js
it runs on, so nothing else is needed on `PATH`. A release made before Planar
Explorer has no page; `lgts update` to a later one adds it.

## Known limits

- `lgts forma explorer` needs a Forma later than 0.2.0: that one and earlier
  open the viewer through `ctrn`. `lgts forma serve DIR` works with any of them.
- Centurion Explorer is started with `~/.legatus/bin/centurion-explorer`; it
  opens no browser.

## Documentation

- [Install layout](docs/install.md): what is on disk, and what protects it
- [Moving from ctrn](docs/moving-from-ctrn.md)
- [Contracts between the tools](docs/contracts.md)
- [Cutting a release](docs/release.md)
- [Changes](CHANGELOG.md)

## Development

Go 1.27 and ShellCheck. `make check` runs the whole gate. See
[AGENTS.md](AGENTS.md).

## License

[MIT](LICENSE)
