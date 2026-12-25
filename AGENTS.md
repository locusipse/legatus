# AGENTS.md

Guidance for agents working in legatus.

## What this repository is

Legatus puts Forma, Planar and Centurion behind one command, `lgts`: it installs and updates them, and runs the workflows that need more than one of them.

It depends on the tools; none of them depends on it or names it. It holds only work that crosses tools: a workflow that touches one tool lives with that tool.

## Context routing

| If the work is about… | Read first |
|---|---|
| What `lgts` does, its commands and exit codes | [README.md](README.md); the command tree is in [internal/cli](internal/cli) |
| Installing, updating, check, uninstall and the home's layout | [docs/install.md](docs/install.md), [internal/install](internal/install) |
| Passing commands to a tool | [internal/route](internal/route) |
| Listing and stopping services | [docs/contracts.md](docs/contracts.md), [internal/service](internal/service) |
| The move from `~/.centurion` | [docs/moving-from-ctrn.md](docs/moving-from-ctrn.md), [internal/migrate](internal/migrate) |
| What one tool relies on in another | [docs/contracts.md](docs/contracts.md) |
| The bootstrap script and releases | [docs/release.md](docs/release.md), [install.sh](install.sh), [release/](release) |
| What changed | [CHANGELOG.md](CHANGELOG.md) |
| Go style, layout and tests | [project-standards, Go](https://github.com/locusipse/project-standards/tree/main/go) |
| Git, commits and pull requests | [project-standards, git](https://github.com/locusipse/project-standards/blob/main/general/git.md) |

Register every new top-level document in this table.

## Rules

- No test and no command run for development may touch the real homes
  (`~/.legatus`, `~/.centurion`, `~/.forma`, `~/.planar`) or a running
  service: set `HOME` to a temporary folder and use fake tools
  ([internal/faketools](internal/faketools), [internal/fakerelease](internal/fakerelease)).
- Code stops only what it can verify, and signals no process.
- Releases are built and published only on the owner's go-ahead. No workflow
  runs on a push or a pull request.
- Third-party modules are vendored: etcli-go only in `internal/cli`, the
  SQLite driver only in `internal/sqlitecheck` and tests.

## Verify before reporting done

`make check` (Go and ShellCheck). The release script tests run `sh`, `git`,
`make`, `tar` and `shasum`.

## Git

Branch, open a draft pull request, and sign off every commit (`git commit -s`).
The owner merges.
