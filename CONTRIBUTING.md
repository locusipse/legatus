# Contributing to legatus

The organization's code of conduct and security policy apply; GitHub links
them from this repository.

## Prerequisites

The Go toolchain that `go.mod` names, `make`, `git`, `tar`, `shasum`,
`python3` and ShellCheck. The dependencies are in `vendor/`, so a build needs no network;
`make check` downloads the linter `staticcheck` the first time.

## Build and test

```sh
make check
```

It is the gate: no workflow runs by itself. The tests use stand-ins for the
tools and for the models, and need none of them installed. The end-to-end tests
against built tools are under "Verify before reporting done" in
[AGENTS.md](AGENTS.md); without the variables named there they are skipped.

A test never touches `~/.legatus`, `~/.centurion`, `~/.forma` or `~/.planar`,
and never calls a real model.

## Pull requests

- One logical change per pull request, on a branch named by intent
  (`feat/`, `fix/`, `ref/`, `docs/`, `test/`, `build/`).
- Add an entry under `## Unreleased` in [CHANGELOG.md](CHANGELOG.md) for any
  change a user can see.
- When a change relies on something new in Forma, Planar or Centurion, add it to
  [docs/contracts.md](docs/contracts.md).
- Give the result of `make check` in the pull request.
- Sign off every commit (`git commit -s`).

## Reporting bugs

Open an issue with the output of `lgs check`, your platform and the steps that
show the problem. Leave out private code, paths and credentials. Report security
issues privately, as the security policy says, not in an issue.
