# Settings

`lgs config` lists, sets and checks the settings of `lgs` and of every tool.
Each setting has one owner, which checks a value and writes it in its own file.
`lgs` passes the command on and opens no tool's file
([what it relies on](contracts.md#settings)).

```sh
lgs config list                              # every tool's settings, and where each is set
lgs config list forma --json                 # one tool's, for a program
lgs config set forma extract.depth parts
lgs config set lgs build.max_cost 25         # asks you: it is money
lgs config check
```

A tool that is not installed, or too old to have `config`, is named, and the
others are shown. Centurion has no `config` command yet, so its settings are
not here: edit its `config.toml`
(`~/.legatus/centurion/config.toml`).

## Widening

A setting that widens what a run may do, such as a program that is run or the
money a model may spend, is set only by a person at a terminal, who types
`yes`. From a script or an agent with nobody there, `lgs config set` changes
nothing, prints the command for the person to run and exits 8. The tool that
owns a setting asks the person itself, so calling the tool directly is no way
around.

## Settings of lgs

In `config.toml` of the Legatus home. Comments and unknown keys are kept, and
removing a line returns a setting to its default.

| Name | Is | Default | Allowed (USD) | Widens |
|---|---|---|---|---|
| `build.max_cost` | the most `lgs build` spends when `--max-cost` is not given | `10` | 0.05 to 50 | yes |
| `here.max_cost` | the same of `lgs .` | `20` | 0.05 to 500 | yes |

## The tools' settings

Forma and Planar describe their own:
[Forma](https://github.com/locusipse/forma/blob/main/docs/guides/settings.md),
[Planar](https://github.com/locusipse/planar/blob/main/docs/guides/settings.md).
An environment variable overrides a tool's file, and `list` shows which one.
The programs in `~/.legatus/bin` set some of those variables, such as
`CENTURION` for Forma, so in an install that value wins over what you set.

## The documents

`list --json` and `check --json` print `format` (`config.v1`) and `tools`, one
object each with `tool` and either `config` (the tool's own document),
`unavailable` or `error`.
