# AGENTS.md

Guidance for agents working in legatus. This repository is public: see
[Contributing](CONTRIBUTING.md) and the [MIT license](LICENSE).

## What this repository is

Legatus puts Forma, Planar and Centurion behind one command, `lgs`: it installs and updates them, and runs the workflows that need more than one of them and the delivery loop.

It depends on the tools; none of them depends on it or names it. It holds work that crosses tools, and the delivery loop, of which `lgs build` is the first step, though a build reads only Forma. A workflow that touches one tool and is no part of that loop lives with that tool.

## Context routing

| If the work is about… | Read first |
|---|---|
| What `lgs` does, its commands and exit codes | [README.md](README.md); the command tree is in [internal/cli](internal/cli) |
| Installing, updating, check, uninstall and the home's layout | [docs/install.md](docs/install.md), [internal/install](internal/install) |
| The screen `lgs` opens alone | [docs/running.md](docs/running.md#the-screen), [docs/contracts.md](docs/contracts.md#the-screen), [internal/screen](internal/screen), [internal/cli/front.go](internal/cli/front.go) |
| What a run's step is given of the person's: homes, git identity | [docs/running.md](docs/running.md#what-a-step-is-given), [internal/cli/environment.go](internal/cli/environment.go), [internal/tool/gituser.go](internal/tool/gituser.go) |
| `lgs config`: lgs's own settings, the tools' listings and what only a person sets | [docs/settings.md](docs/settings.md), [docs/contracts.md](docs/contracts.md#settings), [internal/config](internal/config), [internal/cli/config.go](internal/cli/config.go) |
| The plugin for Claude Code and Codex: the skill that proposes settings, its evals | [plugins/legatus](plugins/legatus/README.md), [evals/settings](evals/settings), [docs/contracts.md](docs/contracts.md#legatuss-plugin) |
| Passing commands to a tool | [internal/route](internal/route) |
| Starting, following and answering work on Centurion | [docs/running.md](docs/running.md), [internal/run](internal/run) |
| Forma's commands under lgs's names (`repair`, `catch-up`, `.`, `new`), and runs left from before | [docs/running.md](docs/running.md#short-names-for-formas-commands), [internal/cli/short.go](internal/cli/short.go), [internal/cli/legacy.go](internal/cli/legacy.go), [internal/onboard](internal/onboard), [internal/links](internal/links), [workflows/](workflows) |
| Building, reviewing and fixing a design, `lgs build`, its workflows and rehearsal | [docs/running.md](docs/running.md#building-a-design), [docs/contracts.md](docs/contracts.md#what-a-build-reads-and-writes), [internal/build](internal/build) (what is decided from data alone: [rules](internal/build/rules) and [inquiry](internal/inquiry); fixing: [fix.go](internal/build/fix.go); what a person decides: [steer.go](internal/build/steer.go), [asked.go](internal/links/asked.go), [answers.go](internal/links/answers.go)), [internal/cli/build.go](internal/cli/build.go), [workflows/build](workflows/build), [workflows/build-unit](workflows/build-unit), [workflows/build-draft](workflows/build-draft), [workflows/review](workflows/review), [internal/standin](internal/standin) |
| A project's profile and the step that drafts it | [docs/running.md](docs/running.md#the-profile), [internal/profile](internal/profile), [internal/cli/profile.go](internal/cli/profile.go), [workflows/assess](workflows/assess), [workflows/assess-draft](workflows/assess-draft) |
| Running a tool's command, git, and wording a project's text | [internal/tool](internal/tool), [internal/textual](internal/textual) |
| The workflow folders, and their tables in Centurion's `config.toml` | [docs/install.md](docs/install.md), [workflows/](workflows), [internal/folders](internal/folders) |
| Planar Explorer in an install | [docs/contracts.md](docs/contracts.md#planar-explorer), [release/build-planar-explorer.sh](release/build-planar-explorer.sh), [internal/install/launcher.go](internal/install/launcher.go) |
| Listing and stopping services | [docs/contracts.md](docs/contracts.md), [internal/service](internal/service) |
| The move from `~/.centurion` | [docs/moving-from-ctrn.md](docs/moving-from-ctrn.md), [internal/migrate](internal/migrate) |
| What one tool relies on in another | [docs/contracts.md](docs/contracts.md) |
| The bootstrap script and releases | [docs/release.md](docs/release.md), [install.sh](install.sh), [release/](release) |
| What changed | [CHANGELOG.md](CHANGELOG.md) |
| Go style, layout and tests | [project-standards, Go](https://github.com/locusipse/project-standards/tree/main/go) |
| Git, commits and pull requests | [project-standards, git](https://github.com/locusipse/project-standards/blob/main/general/git.md) |
| Proposing a change | [CONTRIBUTING.md](CONTRIBUTING.md) |

Register every new top-level document in this table.

## Rules

- No test and no command run for development may touch the real homes
  (`~/.legatus`, `~/.centurion`, `~/.forma`, `~/.planar`) or a running
  service: set `HOME` to a temporary folder and use fake tools
  ([internal/faketools](internal/faketools), [internal/fakerelease](internal/fakerelease),
  [internal/fakedaemon](internal/fakedaemon), [internal/fakehost](internal/fakehost),
  [internal/fakeforma](internal/fakeforma)).
- Code stops only what it can verify, and signals no process.
- Releases are built and published only on the owner's go-ahead. No workflow
  runs on a push or a pull request.
- Third-party modules are vendored: etcli-go only in `internal/cli`, etui-go
  only in `internal/run` and `internal/screen`, the SQLite driver only in
  `internal/sqlitecheck` and tests.

## Verify before reporting done

`make check` (Go, ShellCheck and the plugin's model-free tests, which need
`python3`; `make plugin-test` runs those alone). The release script tests run
`sh`, `git`, `make`, `tar` and `shasum`.

With `LGS_E2E_CENTURION` and `LGS_E2E_CENTURIOND` naming a built
Centurion's programs, `go test` also installs, starts and follows runs against
them, in temporary homes; `LGS_E2E_CENTURION` alone runs every workflow's
rehearsal. With `LGS_E2E_FORMA` and `LGS_E2E_PLANAR` too,
`lgs repair`, `lgs catch-up` and `lgs .` run on two linked projects and a
folder of repositories, also for runs an earlier `lgs` left open, and `lgs build` through to a built branch, with a
stand-in for the model. With the last two alone, `internal/onboard` runs its apply tests
on them. With `LGS_E2E_PAGE` naming a checkout of Planar Explorer,
`LGS_E2E_PLANAR` and a `LGS_E2E_FORMA` built with its viewer,
`internal/releasescripts` builds the page's archive, installs it and runs it;
that needs `node` and `npm`. With all four of the first, pass `-timeout 60m`: `internal/cli` alone takes
half an hour on a busy machine. Without them those tests are skipped.

The evals beside the model steps replay their recordings in the same
tests. After a change to a turn, record them again with
`LGS_RECORD=1 go test -run TestEvals ./internal/workflows`; the recordings are
the stand-in's, not a model's: `internal/fakehost` answers the turns.
The evals of `build-unit` and `review` also hold a grant to run `/usr/bin/false`
in `/var/empty`, which no case uses. An eval reads no list of what a run may be
granted: the command names both, and the tests do
(`centurion eval --allow-folder /var/empty --allow-program /usr/bin/false ...`;
give the paths as they resolve). The folder is empty and only root writes it;
where there is none, as on some Linux systems, an eval of the two is refused and
names it.

The live evals of the plugin's skill call models and cost money: run them only
on the owner's go-ahead, with the telemetry endpoint set
([evals/settings/live.py](evals/settings/live.py)).

## Git

Branch, open a draft pull request, and sign off every commit (`git commit -s`).
The owner merges.
