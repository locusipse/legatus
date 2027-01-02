# Changelog

## Unreleased

- **Every answered question reaches the design.** `lgs build` drafts the change
  that follows from it, whoever asked, such as Forma's intake, five answers a
  draft, and asks you to accept it before it plans. This holds for old answers
  too: the first build of a project that has some may ask about them, and more
  than one run may be needed.
- **From an idea to a build by what the screens say.** `lgs new` ends with the
  next step and makes the first commit of a repository it made; a design that is
  not green says of each thing what is missing and which command helps.
- **A build says more of what it does.** Before it starts: why a program may have
  to be allowed and for what that holds, and about how often each command runs.
  While it runs: the commands and for how long. At its end: how to look at the
  branch and merge it. Evals that no build runs, or whose judgement is out of
  date, are named by what they say.
- **A stopped Centurion stays stopped.** An open screen no longer starts it again
  under a run that has not ended.
- **Each command of a build's evals is a step of the run**, run by Centurion and
  shown in its history. The first build of a project asks you to allow the
  programs its commands name, and `lgs build` refuses one whose program is not
  found ([what a build may run](docs/running.md#what-a-build-may-run)). A heavy
  command holds its slot alone.
- **Centurion backs up and restores its own database** (`db backup`, `db
  restore`), and `lgs` calls it: before an update, and going back. Without a
  backup of the version gone back to, or with a damaged database, nothing
  changes and the steps to go on with an empty database are printed.
- **An update to a newer Centurion brings its database up to date**, after the
  backup of it, so that runs can still be listed. It starts no run and no daemon,
  and ends by naming the runs that have not ended
  ([the database](docs/install.md#the-database-and-going-back)).
- **`lgs update` asks first when something that changed since your last version
  could affect a workflow of yours**, or it could not be checked: the release's
  Centurion says which, and in which words. Without a terminal `lgs` then
  changes nothing and exits with 1; `--go-on` or `LGS_GO_ON=1` goes on.
  `lgs install` over an older release, or over a kept database, does the same
  ([workflows that would stop](docs/install.md#workflows-that-would-stop)).
- **An update is refused before it downloads the tools** while Centurion's
  daemon is at work, and `lgs check` says what an update that stopped with only
  `lgs` replaced left behind. Advice to stop the daemon says that a model turn
  under way is lost and still paid.
- **`lgs repair`, `lgs catch-up` and `lgs .` are now short names of Forma's
  `forma repair`, `forma catch-up` and `forma project onboard`**, and `lgs new`
  of `forma project start`. Options and exit status are Forma's, so scripts that
  read them see other messages and codes, and a yes given to a `legatus/...`
  workflow does not carry to `forma/...`. A run that was open goes on for one
  release ([short names](docs/running.md#short-names-for-formas-commands)).
- `lgs repair`, `lgs catch-up` and `lgs .` refuse an argument before anything
  starts: an unknown flag, a value that cannot be read, an empty word and a flag
  that would do nothing where it is given, such as `--max-cost` for `lgs .` in a
  repository. `--stop` also stops a run that an earlier `lgs` left open.
- `lgs . <folder>` finds what an earlier `lgs` left open or approved also when
  the folder's name is written in another letter case on a disk that ignores it,
  and no longer starts a second proposal beside it.
- `--max-cost inf` is refused like any other value that is no amount.
- The `forma` launcher names the install's Planar home too, so the steps of
  Forma's workflows record projects in the install's registry.
- `lgs build` counts only the `.md` files of a specs folder as specs that are
  not committed.
- `lgs build` changes a design with Forma's own commands. `lgs build`, `lgs
  repair` and `lgs catch-up` need a Forma with `forma change`, and refuse an
  older one before anything starts. A followed answer is one commit, with its
  specs, instead of up to three; a stop while Forma makes it no longer undoes
  it; and a question that is open is no longer committed with what you wrote
  into it. A build that waits at its question goes on after the update.
  A followed answer now also stops at a spec that is not committed and is not
  what the change writes, where possible before a model drafts. `lgs build`
  shows Forma's words for a change that it cannot put back, and says when Forma
  put one back; a draft is paid for again only when its edits were refused; and
  `lgs build --stop` names the commit of each answer's change that the build
  made, also one that is being made or was just made.
- `lgs build` no longer advises `forma spec` while a spec holds changes that are
  not committed, which that command writes over: it names the files.
- **Every start that names a folder or a program Centurion's `config.toml` does
  not list for that exact workflow waits for you to approve it.** `lgs install`
  lists those of the release's workflows that `lgs` and `forma` start, so those
  ask nothing; any other workflow asks, also one that needs the same folder and
  program ([what an install
  lists](docs/install.md#what-an-install-lists-as-allowed)). An update carries
  what you approved for Legatus's and Forma's workflows over to the new release.
  `lgs` needs a Centurion with `centurion grant carry`, and refuses an older one
  before anything starts.
- The evals of the workflows name the folder and program they may use on the
  command line.
- `lgs stop centurion` stops an idle daemon that an earlier version left
  running: it asks that daemon for its unfinished runs.
- Forma's launcher names itself to Forma, so that what Forma's workflows run
  keeps one path through an update.
- The workflows' manifests list what each needs, its steps, gates and child
  runs and what it answers, and `lgs` now needs a Centurion newer than 0.4.0.
  How many units a build works on at once, how often one is attempted and how
  often the findings of a review are patched are options of the workflow; `lgs`
  runs with their defaults.
- Forma has to be updated too: its workflows are in the new form from the same
  release. `lgs .` refuses a Forma that writes the earlier form before anything
  is paid, and an older Centurion is refused before anything starts; both say
  to run `lgs update` ([updating](docs/install.md#updating)).
- An update to a release with another Centurion, and going back to one, stops
  an idle daemon to back up the database; no other install stops one. `lgs` starts nothing on a Centurion daemon of
  another version than the installed one, joins the runs that are open, and
  says to run `lgs stop centurion`; `lgs install` and `update` say it too. With an
  unfinished run, the refusal to stop says how to answer it, and that it goes
  on under the next daemon when this one is stopped anyway.
- A build that is open can be joined and stopped whatever Centurion is
  installed.
- The rehearsal of `lgs build` lists, in a Centurion home of its own, only its
  stand-in program and its folder, for its copy of the build alone, so another
  workflow cannot run it there.
- The step that rehearses a build removes only folders it made and runs only
  the programs of its install, whatever it is given.
- A plugin for Claude Code and Codex comes with an install: the skill
  `/legatus:settings` reads the machine, proposes settings and sets them through
  `lgs config`; a change that can widen what a run may do is left to you, as the
  command to type. `lgs install` and `update` print how to load it.
- `lgs install`, `update` and `uninstall` take the lock of the settings folder
  while they write Centurion's `config.toml`, so a setting written at the same
  time is not lost, and a failed install puts back only the tables it changed.
- The import of an old install under `~/.centurion` sees a Legatus home, a link,
  a configured database or `CENTURION_HOME` that leads into it also when the path
  is spelled another way, such as in other letter case.
- An old install with unfinished runs in any of its databases is not copied,
  also when no daemon is running, and the commands that answer or cancel them
  are printed. With a Centurion without `db rejoin`, runs of a principal other
  than `local` are not seen; with it, no command to answer such a run is
  printed, as Centurion may refuse it. Runs left in backups and in eval databases do not
  refuse the move; those databases are named.
- A moved or copied Centurion store is joined to its database by the move and by
  every update, where Centurion has `db rejoin`, so its daemon starts. With
  unfinished runs that the other database does not hold, or with nothing there,
  `lgs` names them and asks before it joins; without a yes at the terminal
  nothing is joined. A move is refused while `CENTURION_STORE` is set. An update
  joins a moved store before it backs the database up, so that going back can
  use the backup, and what it prints for an old home names that home's own
  program. Where the join is refused, it says that it cannot go back. A second
  database is joined only, and the commands for the rest are printed. This holds
  too for a setup that an earlier `lgs` moved: every update joins its further
  databases, and `lgs check` is not sound while one is not joined.
- The last words of a copy that was cut off are said by the next install or
  update.
- Copying an old install backs up the copied database and brings it up to date,
  so its runs can be listed at once, and prints the command for each of ctrn's
  Forma projects, which works whatever the folder is called.
- An update refused because a client holds Centurion's daemon says who that may
  be.
- Copying an old install no longer says the old folder may be deleted while a
  link or a setting of the copy still leads into it.
- `lgs check` says when Centurion's store belongs to another database, so that no
  daemon starts.

## v2027.1.1 (2026-12-29)

A fix release. Centurion, Forma, Planar and Planar Explorer are those of
2027.1.0.

- Centurion Explorer 0.3.3: with Centurion 0.4.0 its pages showed no gate, so a
  run waiting for an approval could not be answered there.
- `lgs stop` waits a few seconds for a daemon that has just ended its work,
  instead of refusing at once: right after `centurion pool run`, Centurion's
  daemon says `active_work` for about a second.

## v2027.1.0 (2026-12-28)

- The commands a profile marks heavy wait for a slot of Centurion's pool
  `heavy`, so builds that run at once do not run them side by side, and the run
  screen says what waits and for whom. `lgs build` now needs a Centurion with
  pools.
- What drafting a profile costs is taken from `lgs build --max-cost`.
- A command of a profile may take up to 14100 seconds, and a step of a build
  that runs commands four hours, instead of an hour.
- `lgs build` runs the evals' commands by a profile of each repository: how long
  each may take, and which are heavy. It is kept in the project's folder, never
  in a repository. One that is missing, or out of date because a build file it
  was drawn from changed, is drafted by a model before the build, and you
  approve it. A build says when a build file is there that the profile was not
  drawn from, and when it uses the profile of another branch.
  No command runs without an approved profile: a change of the design that gives
  a repository its first command is committed, and the next build drafts the
  profile first.
- `lgs config` no longer calls Centurion too old, as no version of it has
  `config` yet: it names the `config.toml` to edit. `lgs config check` says
  "1 value is refused" for one.
- An install holds the licences of the third-party code in `lgs`, in
  `share/legatus/THIRD-PARTY-NOTICES.txt`, and a release has the file beside
  `lgs-<platform>`. A component's archive holds its licence notices when the
  component has them.
- `lgs config list`, `set`, `unset` and `check` show, set, unset and check the settings of
  `lgs`, Forma and Planar, through the tool's own `config` command. `config set`
  and `unset` change a setting that widens what a run may do only when a person
  at a terminal agrees. The launchers name the install's Centurion and Planar
  Explorer as installed defaults, so your `forma centurion` and `planar
  explorer` settings hold in an install. The most
  `lgs build` and `lgs .` spend without `--max-cost` can be set.
- `lgs build` asks you in Forma what its review finds that the design has to
  say. A blocking finding about more than one unit gets a second look, which
  says whether the code of one breaks its spec. A gap becomes an open question
  and a conflict a proposed change, and the run ends waiting. A finding you turn
  down blocks nothing until a spec of its units changes. A unit that such a
  finding names is not patched before you decided. After any other answer
  the next `lgs build` drafts the change of the design and asks you to accept it
  before it plans. A review now costs at most 3 USD. The screen says which
  projects wait for you and which can go on.
- `lgs build` patches what its review finds that blocks and breaks a line of a
  unit's spec, and reviews again, at most two rounds in a run, inside the cost
  limit. The units that require a patched one have their evals run again when
  the patch changed what it gives. A patch is a commit of the unit with a
  `Forma-Finding` line. What a review found and no later one found gone, and a
  patch whose dependents are not checked, stay owed across runs, and the branch
  is not ready. A reviewer names a finding that is gone by its ID. Merged work
  owes nothing, unless what requires it is not merged.
  With nothing to build, `lgs build` goes on from a recorded review, checks the
  evals again without a reviewer, or checks what requires a unit whose patch was
  not followed up. A review of an earlier design is not one of this design: a
  new one is offered.
- When every unit is built, `lgs build` has a reviewer that wrote none of it
  read the branch and report findings. With nothing to build and no review, it
  checks the evals and does the review. The result says the branch is ready to
  merge only when no finding is blocking, every eval that is a command passes on
  the reviewed code, no eval fails and the reviewer saw all of it.
- A cost limit always keeps 1 USD for the review. A low limit builds fewer units
  in a run, and the next `lgs build` builds the rest; a limit under 1.05 USD
  builds nothing.
- The progress of `lgs build` names the unit each model works on.
- `lgs .` after a killed step waits for what that step left running before it
  reads, so that an approval is not taken for a plan that is stale.
- A stopped or killed `lgs repair` or `lgs catch-up` is put back again with a
  Forma that commits what it accepts, also one left stuck by an earlier `lgs`.
- A stopped `lgs repair` or `lgs catch-up` leaves no empty folder in `graph/`,
  which kept Forma from reading the project.
- Ctrl-C in a program opened from the screen no longer closes the screen on a
  busy machine, nor answers the "Press Enter" that follows.
- Planar's map opens projects with the install's Forma when `~/.legatus/bin` is
  not on `PATH`.
- The Forma that the release build makes says its version, not `dev`.
- A release holds Planar Explorer with the Node.js it runs on, and `lgs planar
  explorer` opens it. `lgs ps` lists it with its address and `lgs stop` stops
  it. A release made without it still installs and updates.
- The release build copies Forma's workflows, which Forma's program embeds.
- `lgs` alone on a terminal opens a screen of the projects, the work under
  way, the services and the install. It opens Forma's and Planar's screens and
  a run's, and starts `lgs repair` and `lgs catch-up`.
- `lgs`: passes commands to Forma, Planar and Centurion; installs, updates,
  checks and uninstalls them; lists and stops their local services.
- Copies the data and settings of an install under `~/.centurion`.
- `install.sh` and the release scripts.
- A release may hold workflow folders; `lgs install` and `update` list them in
  Centurion's `config.toml`, `uninstall` removes the entries and `check`
  reports what is wrong with them. The release gains a `legatus` archive.
- Work on Centurion is shown on a run screen: `lgs follow <run>` returns to
  it, `--stop` stops it.
- `lgs repair` repairs links between projects that point at nothing.
- `lgs catch-up` brings a project's pinned links forward.
- `lgs .` opens the project of a repository, or makes projects of a folder's
  repositories: a model proposes them, you approve the plan and its estimate,
  and Forma makes and, if chosen, extracts them.
- `lgs build [node]` builds what of a project's design is not built, in place
  of Forma's `forma build`: one run plans it, rehearses it, asks once and
  commits each unit that passes its evals to a new branch. The evals' commands
  run as you, with no sandbox.
- A run's steps have an empty home, as Centurion now gives each run. The command
  passes them the homes of Forma and Planar and what git says of who commits
  ([what a step is given](docs/running.md#what-a-step-is-given)), and no home,
  configuration or credential of yours. With no git identity, a repair, a
  catch-up and `lgs .` start nothing.
- Forma's launcher names the install's Centurion (`CENTURION`,
  `CENTURION_HOME`), so that `forma extract` finds it.
