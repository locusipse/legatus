# Changelog

## Unreleased

- A release holds Planar Explorer with the Node.js it runs on, and `lgts planar
  explorer` opens it. `lgts ps` lists it with its address and `lgts stop` stops
  it. A release made without it still installs and updates.
- The release build copies Forma's workflows, which Forma's program embeds.
- `lgts` alone on a terminal opens a screen of the projects, the work under
  way, the services and the install. It opens Forma's and Planar's screens and
  a run's, and starts `lgts repair` and `lgts catch-up`.
- `lgts`: passes commands to Forma, Planar and Centurion; installs, updates,
  checks and uninstalls them; lists and stops their local services.
- Copies the data and settings of an install under `~/.centurion`.
- `install.sh` and the release scripts.
- A release may hold workflow folders; `lgts install` and `update` list them in
  Centurion's `config.toml`, `uninstall` removes the entries and `check`
  reports what is wrong with them. The release gains a `legatus` archive.
- Work on Centurion is shown on a run screen: `lgts follow <run>` returns to
  it, `--stop` stops it.
- `lgts repair` repairs links between projects that point at nothing.
- `lgts catch-up` brings a project's pinned links forward.
- `lgts .` opens the project of a repository, or makes projects of a folder's
  repositories: a model proposes them, you approve the plan and its estimate,
  and Forma makes and, if chosen, extracts them.
- `lgts handoff <node>` hands a green cluster of a project's graph over to be
  built: it plans the builds, runs Forma's build against stand-ins, estimates
  and stops for you, then runs `forma build`.
- A run's steps have an empty home, as Centurion now gives each run. The command
  passes them the homes of Forma and Planar and what git says of who commits
  ([what a step is given](docs/running.md#what-a-step-is-given)), and no home,
  configuration or credential of yours. With no git identity, a repair, a
  catch-up and `lgts .` start nothing.
- Forma's launcher names the install's Centurion (`CENTURION`,
  `CENTURION_HOME`), so that `forma extract` finds it.
