# AGENTS.md

Guidance for agents working in legatus.

## What this repository is

Legatus puts Forma, Planar and Centurion behind one command, `lgts`: it installs and updates them, and runs the workflows that need more than one of them.

It depends on the tools; none of them depends on it or names it. It holds only work that crosses tools: a workflow that touches one tool lives with that tool.

## Context routing

| If the work is about… | Read first |
|---|---|
| The `lgts` command, installing and updating, the cross-tool workflows | `cmd/lgts/`, once built |
| Go style, layout and tests | [project-standards, Go](https://github.com/locusipse/project-standards/tree/main/go) |
| Git, commits and pull requests | [project-standards, git](https://github.com/locusipse/project-standards/blob/main/general/git.md) |

Register every new top-level document in this table.

## Verify before reporting done

`go vet ./... && test -z "$(gofmt -l .)" && go test ./...`

## Git

Branch, open a draft pull request, and sign off every commit (`git commit -s`).
The owner merges.
