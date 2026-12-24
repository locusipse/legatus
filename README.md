# legatus

Legatus puts Forma, Planar and Centurion behind one command, `lgts`: it
installs and updates them, passes commands to them, and lists and stops their
local services. Each tool also installs and runs without it.

Status (2026-12-24): the commands below are built and tested against fake
tools and local release folders. No release is published, and nothing has run
against the real tools or on Linux. The terminal interface and the cross-tool
workflows are not built.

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
| `lgts forma ...`, `lgts planar ...`, `lgts centurion ...` | Runs that tool with everything that follows. Without an install, runs the one on `PATH` |
| `lgts install` | Installs Forma, Planar, Centurion and Centurion Explorer at the versions one release names; run again, it repairs |
| `lgts update` | Replaces `lgts`, then the tools. `--release NAME` goes to a named release |
| `lgts check` | Verifies the install and says whether another release is available. Changes nothing |
| `lgts uninstall` | Removes the programs and keeps each tool's data and settings |
| `lgts ps` | Lists the running local services |
| `lgts stop [tool]` | Stops the viewers, open or not, and the daemon if it is idle |

`lgts` alone prints help. Exit codes: 0 done; 1 failed, a broken install, or
a service left running; 2 bad arguments; 3 another run holds the home; 127
the tool is not installed. A command passed to a tool exits with the tool's
own code.

## Each tool's home

Each tool keeps its data in a folder of the Legatus home: `forma`, `planar`,
`centurion`. The programs in `~/.legatus/bin` set the tool's own setting
(`FORMA_HOME`, `PLANAR_HOME`, `CENTURION_HOME`) and run it, so a tool started
from `PATH` and through `lgts` finds the same home. A value you have set
yourself wins.

The released Forma and Planar do not read their setting yet, so they still use
`~/.forma` and their usual ledger.

## Services

`lgts ps` and `lgts stop` find the Centurion daemon by its own locks and
status command, and the Forma viewer and Centurion Explorer by the control
socket their launcher gives them. A viewer started another way is not seen.
Planar runs no service. A viewer is stopped even while a window is open on it.
A daemon that is working, held or has unfinished runs is left running; the
viewers have been stopped by then. No process is ever signalled.

## Known limits

- `lgts forma explorer` does not work: the released Forma opens its viewer
  through `ctrn`. Use `lgts forma serve`.
- Explorer is started with `~/.legatus/bin/centurion-explorer`; it opens no
  browser.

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
