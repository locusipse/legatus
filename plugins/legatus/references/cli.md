# The lgs command line

The skill reaches Legatus only through `lgs`, from the shell.

## Find it

`lgs` on `PATH`; else the one of the install. Use the path the block prints in
place of `lgs` in the lines of the skill. When it prints `missing`, say that
Legatus is not installed and stop.

```sh resolve
command -v lgs || { [ -x "${LEGATUS_HOME:-$HOME/.legatus}/bin/lgs" ] && echo "${LEGATUS_HOME:-$HOME/.legatus}/bin/lgs"; } || echo missing
```

## What the skill runs

| Command | Does |
|---|---|
| `lgs config list [TOOL] [--json]` | every setting, its value, where that is set, its default, allowed values and whether it widens |
| `lgs config check [TOOL] [--json]` | every value that is refused, and keys that are no setting |
| `lgs config set <TOOL> <NAME> <VALUE>` | the owner of the setting checks the value and writes it |
| `lgs config unset <TOOL> <NAME>` | returns the setting to its default |

`TOOL` is `lgs`, `forma`, `planar` or `centurion`.

| Exit | Means |
|---|---|
| 0 | done |
| 1 | refused, not agreed, or a tool could not be read or written; the message says which |
| 2 | the command line is wrong |
| 8 | the setting widens what a run may do and no person is at a terminal; nothing was changed, and the command to run is printed |
| 127 | the tool is not installed |

The documents of `list --json` and `check --json` have `format` `config.v1` and
`tools`, one object each with `tool` and `config`, `unavailable` or `error`.
