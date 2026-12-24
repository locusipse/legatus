# Contracts between the tools

What the code relies on. No tool's code names Legatus; a change to any of
these in a tool needs the matching change here. Status (2026-12-24): taken from
the tools' sources; none has been tried against a real tool.

## Release archives

Offered by each component; relied on by `lgts install`
([internal/install](../internal/install/install.go)).

- `<component>-<version>-<platform>.tar.gz` with `bin/` and optionally
  `share/`.
- Programs: `forma`, `planar`, `centurion`, `centuriond`,
  `centurion-explorer`. No component ships `lgts`, and no two share a name.

## Forma

| Relied on | Used by | Status |
|---|---|---|
| `FORMA_HOME`, an absolute folder, is its home | launcher | Not in Forma 0.2.0 |
| `forma --version` prints its version and does nothing else | check | |
| `forma serve`: with `CTRN_CONTROL` set, listens there (below) | ps, stop | |

## Planar

| Relied on | Used by | Status |
|---|---|---|
| `PLANAR_HOME` names its home | launcher | Not read by Planar yet |
| `planar --version` | check | |
| `make dist` writes `dist/planar-aarch64-macos`, `-aarch64-linux-musl`, `-x86_64-linux-musl` and `dist/SHA256SUMS` | release | Needs a tag that has this target |

Planar runs no service.

## Centurion

| Relied on | Used by |
|---|---|
| `CENTURION_HOME` is its home, with `config.toml` | launcher, ps, stop |
| The database is `[daemon] database` of `config.toml`, relative to the home, else `data/centurion.db`, unless `CENTURION_DATABASE` or `--database` says otherwise | ps, stop, migration |
| The daemon holds `flock` on `<database>.serve.lock` (its process ID inside) and `<database>.centuriond.lock` (`pid N (what)`); a run without a daemon holds the second | ps, stop, migration |
| `centurion --daemon join --json serve status` prints `{"served":false}` or `{"served":true,"daemon":{"pid","mode","reason","retires_in_ms","holds":[]}}`; `mode` is `on_demand` or `long_running`; `reason` is `within_cooldown` or `none` when idle | ps, stop, migration |
| `... run list` prints an array of the unfinished runs, each with `id` and `status` | stop, migration |
| `... serve stop` returns once the lock is free | stop, migration, uninstall |
| `centurion version` | check |

`serve stop` stops a busy daemon too, so `lgts stop` asks first and stops only
one that is `on_demand`, idle, unheld and has no unfinished run. A daemon
started by hand does not say whether it is working and is left running.

A daemon on a database named only by `CENTURION_DATABASE` or `--database`
belongs to no home and is not listed.

## Centurion Explorer

| Relied on | Used by |
|---|---|
| `centurion-explorer` reads `CENTURION_HOME` and the home's `config.toml`, and starts the program `EXPLORER_DAEMON_COMMAND` names | launcher |
| Explorer reads Centurion's store only when `EXPLORER_CENTURION` (the program) and `EXPLORER_CENTURION_STORE` (the file) are both set | launcher |
| The store is `CENTURION_STORE`, else `<database stem>-store.db` beside the engine database | Explorer launcher |
| With `CTRN_CONTROL` set, listens there (below) | ps, stop |

The launcher in `bin/` sets `EXPLORER_DAEMON_COMMAND` to `<home>/bin/centuriond`
and `EXPLORER_CENTURION` to `<home>/bin/centurion`, because the programs are
not in Centurion's home, and puts `<home>/bin` first on `PATH`. It also sets
`EXPLORER_CENTURION_STORE`, because an archive's launcher may not. The launcher
in the archive ([release/explorer-launcher.sh](../release/explorer-launcher.sh))
sets `EXPLORER_CENTURION_DATABASE`, `EXPLORER_CENTURION_STORE`,
`EXPLORER_SOCKET`, `EXPLORER_DAEMON_IDLE_EXIT` and `PORT`. A value already set
wins.

## Centurion's plugin

`share/centurion` is in the Legatus home (`<home>/share/centurion`), not in
Centurion's home (`<home>/centurion`). A plugin marketplace is registered with
that path.

## The control socket of a viewer

Offered by `forma serve` and Explorer, on the unix socket `CTRN_CONTROL`
names. One line in, one line of JSON out:

- `status` answers `{"pid","uptime_ms","retires_in_ms"}`; `retires_in_ms` is
  -1 while active and -2 with no timeout.
- `stop <its own pid>` shuts it down and answers. Another ID is ignored.

The launchers set it to `<home>/run/f<pid>.sock` or `e<pid>.sock`, where
`<pid>` is the viewer's own. `lgts` accepts an answer only with that ID. A
home too long for a unix socket path (103 bytes) gets no socket.

## An install under ~/.centurion

Offered by the retired installer; read by the migration
([internal/migrate](../internal/migrate/migrate.go)).

- Data and settings are everything but `bin/`, `share/`, `current`,
  `versions/`, `manifest.json`, `.lock`, `run/`, `tools/`, `commands/`,
  `ctrn.json` and `forma-projects.json` with its lock.
- A link out of the old folder is copied as what it leads to when it is
  `config.toml`, `data`, a database (`.db`, `.sqlite`, `.sqlite3`) or on the
  way to the configured one.
- ctrn records each viewer it started in `run/ctrn/<port>.json`
  (`{"Name","PID"}`), with its control socket at `run/ctrn/control/<port>.sock`
  or `run/ctrn/c/<port>`; older installs used `~/.config/ctrn`. A record with
  no answering socket counts as running only while something listens on its
  port.
