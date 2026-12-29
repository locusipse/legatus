# The Legatus plugin

The plugin for Claude Code and Codex that comes with Legatus. It holds:

| Part | Where | What it is |
|---|---|---|
| Skill | `skills/settings/` | Reads the machine and the settings, proposes values, sets them through `lgs config`, and hands you the command for a change that can widen what a run may do (`/legatus:settings`) |
| Agent | `agents/settings-advisor.md` | Reads and proposes; sets nothing (Claude Code) |
| References | `references/` | What it runs of `lgs`, and what differs between hosts |

`lgs config set` and `unset` ask for a typed `yes` at a terminal before they
change a setting that widens what a run may do. That is all that is enforced.
It does not stop an agent that imitates a terminal, an environment variable, or
an edit of the file. That the skill and the agent set nothing you did not agree
to, and edit no file, is an instruction to the model: your host's permissions
are what hold an agent back.

## Where it is

An install carries it under the Legatus home, `<home>/share/legatus/plugins/legatus`,
with the marketplace file in `<home>/share/legatus/.claude-plugin/marketplace.json`.
The home is `$LEGATUS_HOME`, else `~/.legatus`. A checkout has it in
`plugins/legatus`, and the marketplace file at the repository root.

## Load it

With the marketplace's folder: `<home>/share/legatus` for an install, or the
repository root for a checkout. `lgs install` prints these lines.

```sh
claude plugin marketplace add ~/.legatus/share/legatus
claude plugin install legatus@legatus

codex plugin marketplace add ~/.legatus/share/legatus
codex plugin add legatus@legatus
```

Start a new session. When an update brings another version of the plugin:

```sh
claude plugin marketplace update legatus
claude plugin update legatus@legatus

codex plugin add legatus@legatus
```

To remove it: `claude plugin uninstall legatus@legatus` or
`codex plugin remove legatus@legatus`, then `plugin marketplace remove legatus`
of the same host. `lgs uninstall` removes the files, not the registration.
