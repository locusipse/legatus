# Host contract

The plugin runs on Claude Code and on Codex from the same files. This is the
only place that says what differs between them.

| | Claude Code | Codex |
|---|---|---|
| Plugin root | `${CLAUDE_PLUGIN_ROOT}` | The directory two levels above the installed `SKILL.md` being run |
| References | `${CLAUDE_PLUGIN_ROOT}/references/<name>.md` | `../../references/<name>.md`, relative to that `SKILL.md` |
| Reading and proposing | the `settings-advisor` agent may do steps 1 to 3 and returns the table; the session does step 4 | the session does every step |

- The skill reaches `lgs` only through the shell, which inherits the
  environment the host passes to it (`LEGATUS_HOME` among it).
- On any other host, or when the host cannot be told apart, stop before the
  first command and say so.
