# Settings

`lgs config` lists, sets, unsets and checks the settings of `lgs` and of every tool.
Each setting has one owner, which checks a value and writes it in its own file.
`lgs` passes the command on and opens no tool's file
([what it relies on](contracts.md#settings)).

```sh
lgs config list                              # every tool's settings, and where each is set
lgs config list forma --json                 # one tool's, for a program
lgs config set forma extract.depth parts
lgs config set lgs build.max_cost 25         # asks you: it is money
lgs config unset forma extract.depth         # back to the default
lgs config check
```

A tool that is not installed, or has no `config` command, is named, and the
others are shown. Centurion has no `config` command yet, so its settings are
not here: edit its `config.toml`, which `lgs config` names
(`~/.legatus/centurion/config.toml` in an install).

## Widening

`config set` and `config unset` change a setting that widens what a run may do, such as a program
that is run or the money a model may spend, only when a person at a terminal
types `yes`. From a script or an agent with nobody there, `lgs config` then
changes nothing, prints the command for the person to run and exits 8. The tool
that owns a setting checks the value and asks the person itself, so its own
`config set` and `unset` ask too. A value the tool refuses is refused with its reason,
before anyone is asked. Unsetting what is not set needs nobody. Only these two
commands are gated: an environment variable, a
flag and an edit of the file are not, and a program that imitates a terminal can
type `yes`. `lgs` takes no name or value that starts
with `-`.

## A skill that proposes values

Legatus's [plugin](../plugins/legatus/README.md) for Claude Code and Codex has
the skill `/legatus:settings`. It reads the machine and `lgs config list`,
proposes values, sets what you say yes to that does not widen, and hands you the
command for each change that does.

## Settings of lgs

In `config.toml` of the Legatus home. It takes a part of TOML, one line at a time:
`[table]` lines, `key = value` lines and comments. A key is letters, digits,
`_` and `-`, with dots between parts, and a value is a string on one line, a
decimal number, `true` or `false`. Anything else, such as an array, an inline
or quoted table, a multi-line string or a key written twice, is refused with
the file and the line: nothing is then read from the file or written to it.
`set` rewrites the one value and keeps the comments and the keys it does not
know; of two at once, the second waits for the first. A `config.toml` that is a
link is written where it leads, and a link that leads nowhere is refused. To
return a setting to its default, use `lgs config unset` or remove its line.
`unset` removes a comment on that line too, and shows the line it removes.

| Name | Is | Default | Allowed (USD) | Widens |
|---|---|---|---|---|
| `build.max_cost` | the most `lgs build` spends when `--max-cost` is not given | `10` | 0.05 to 50 | yes |
| `here.max_cost` | the same of `lgs .` | `20` | 0.05 to 500 | yes |

## The tools' settings

Forma and Planar describe their own:
[Forma](https://github.com/locusipse/forma/blob/main/docs/guides/settings.md),
[Planar](https://github.com/locusipse/planar/blob/main/docs/guides/settings.md).
An environment variable you set overrides a tool's file, and `list` shows which
one. In an install, the programs in `~/.legatus/bin` name the install's
Centurion for Forma (`FORMA_INSTALLED_CENTURION`) and its Planar Explorer for
Planar (`PLANAR_INSTALLED_EXPLORER`). These are installed defaults, which your
`centurion` and `explorer` settings override. A Forma from before
`config` is given `CENTURION` instead, and a Planar from before it finds the
page on `PATH`. The short names of Forma's commands give it the install's Planar as
`FORMA_PLANAR`, but not where Forma's file has a `planar` line, such as
`planar = "off"`.

## The documents

`list --json` and `check --json` print `format` (`config.v1`) and `tools`, one
object each with `tool` and either `config` (the tool's own document),
`unavailable` or `error`.
