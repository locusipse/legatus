# Contracts between the tools

What the code relies on. No tool's code names Legatus; a change to any of
these in a tool needs the matching change here. Status (2026-12-29): taken from
the tools' sources. The workflow folders, starting, following, link repair and
catching up have been tried against builds of Forma, Planar and Centurion, with
a stand-in for the model, and so have making projects from a folder and
building a design. Releases 2027.1.0 and 2027.1.1 were installed and tried
([cutting a release](release.md)). `workflow digest`, `grant carry` and the
checksums of `forma workflows --json` have been tried only against stand-ins.

## Release archives

Offered by each component; relied on by `lgs install`
([internal/install](../internal/install/install.go)).

- `<component>-<version>-<platform>.tar.gz` with `bin/` and optionally
  `share/`.
- Programs: `forma`, `planar`, `centurion`, `centuriond`,
  `centurion-explorer`, `planar-explorer`. No component ships `lgs`, and no two share a name.

## Forma

| Relied on | Used by | Status |
|---|---|---|
| `FORMA_HOME`, an absolute folder, is its home | launcher, the steps of a run | Not in Forma 0.2.0 |
| The git that Forma starts keeps `GIT_CONFIG_GLOBAL` and `GIT_CONFIG_NOSYSTEM` | the identity and ignore file of a step's commits ([what a step is given](running.md#what-a-step-is-given)) | Tried against a build |
| `forma --version` prints its version and does nothing else | check | |
| `forma serve`: with `CTRN_CONTROL` set, listens there (below) | ps, stop | |

### Links between projects

Used by `lgs build`, and for one release by the steps of a repair or catch-up
that an earlier `lgs` started ([internal/links](../internal/links)).
`lgs` opens no file of a project but the specs, which Forma generates: before it
commits the ones a change of the design makes, it compares what is there and not
committed with what Forma writes, to leave the person's work alone.

| Relied on | Used for |
|---|---|
| `forma link list [--project P] --json`: the project's ID, and for each link the node, the other project, the item, its names, `follow`, `checked`, `state`, `versions` with `changes_item`, and `uncommitted`; `-h` succeeds | finding broken links and pinned ones behind; refusing an older forma |
| `forma project list --json`: `id`, `name`, `folder`; it prints the list when a project cannot be read | the folders |
| `forma query <folder> status`, then `evals <node>`: a promise or budget names what it is about in `subject`, names joined by `, `; a budget's limit is `under` | what a project exposes now |
| `forma query <folder> node <node>` | what a requiring node says of itself |
| `forma query <folder> inbox`; `forma drop --name N <folder> -`; `forma intake <folder> <drop>`, with `graph` and each node's `manifest` and `text` | a change set (on a copy, to read it) |
| `forma change read --project P`, with `FORMA_HOME` naming a folder whose `projects/` holds a copy of the project: `"forma":"change-read"`, `"version":1` and `nodes` with `id`, `name`, `kind`, `manifest` and `text`; `forma change apply -h` succeeds | reading manifests; refusing an older forma |
| `forma propose --edits - --from <drop> --json <folder>` with `id`, `applies`, `why`; a `null` key takes it away | a change set |
| `forma record <folder> <proposal> accepted`, which may commit the accepted change and the proposal, under the subject `Accept: <proposal name>` | applying it; knowing that commit as the change's |
| `forma link add [--pin] --project P <node> <project> <name>` and `forma link move --project P <node> <item>`, each committing what it writes | the links |
| `forma link add` and `link move` record the last commit of the other project's folder, and `link list --json` gives it as `checked.commit` | holding the record to the commit that was shown |
| A project folder is a git repository of its own, with its graph in `graph/` | the uses of git below |
| A node is a folder of `graph/`, where Forma writes `node.json`, `text.md`, `change.diff` and `report.json` | telling the files of a change that git ignores from the person's |

Forma has no command for these, so `lgs` uses git in the project folder:

| Missing in Forma | What `lgs` does |
|---|---|
| Removing or re-pointing a link (`link remove`, `link replace`) | removes the entry by a change set |
| The commit a project is at | `git rev-parse HEAD` in its folder |
| A commit for the drop of an accepted change set, and for the change set where Forma does not commit it | `git add` and `git commit` of `graph/` |
| A change of several commands, whole or not at all | refuses a graph with uncommitted changes; on failure or a stop puts `graph/` and `HEAD` back; after a kill does it later, with `git stash` for what is not committed |
| Which commit a killed `link add` or `link move` made | takes one that changes only `graph/` with the subject `Link <node> to <item> of <project>`, `Move a link record` or `Move <n> link records` |
| Which commit a killed `record` made | takes one with the subject `Accept: ` and the name of the change's own proposal that changes only what the change covers |
| Trying a change set, or showing manifests, without writing to the project | `git clone` to a temporary folder, and forma there |

And these it does without:

| Missing in Forma | What follows |
|---|---|
| Listing what a project exposes, with IDs, now or at a commit | An item with neither promise nor budget, or a name two nodes expose, cannot be proposed; what an old item promised is not shown |
| Showing what an item takes, gives or fails, and which of its members changed since a commit | The question says so, and names the other project's commit |
| Writing a record for a named commit | The record is read back, and the change is undone when it holds another |
| Moving a record to a chosen version | A pinned link only moves to the latest commit |

Forma writes its view in `.forma/` of a folder it is asked about, which its
`.gitignore` leaves out.

### Projects from a folder of repositories

Used by the short names ([what they run](running.md#short-names-for-formas-commands)):
`forma repair`, `catch-up`, `project onboard`, `project start` and `.`, each of
the first four asked for with `-h`, which exits 0 and prints `Usage: forma
<command>`; `project onboard` takes the folder of the current directory;
`project start --file` opens the file named. For one release, the rest of this
section is used by the steps of an onboarding that an earlier `lgs` started
([internal/onboard](../internal/onboard)).

| Relied on | Used for |
|---|---|
| `forma .` | opening the project inside a repository |
| `forma project list --json`: `id`, `name`, `folder`, and `repositories` with `name`, `remote` and `path` | which repositories are in a project |
| `forma project new --name N --as R <dir>` and `forma project add --as R <project> <dir>`, where `<project>` is an ID or a name, which refuse a repository another project holds and tell Planar's registry | making the projects; `FORMA_PLANAR` names the program |
| A project and repository name is letters, digits, `.`, `_` and `-`, not starting with `.` or `-` | checking a proposal before anyone approves it |
| `forma drop --name N <folder> -`, which refuses a used name with `is already used by` and commits nothing; `forma query <folder> inbox` with `id` and `name`; a drop is the folder `graph/<id>` | keeping a requirement between two projects |
| `forma extract` lists its workflows from a folder of Forma's home that Centurion's `config.toml` must name; when it does not, it prints the lines to add and exits 3 | starting each chosen extraction |
| `forma extract --max-cost USD <id>` asks for its own approvals, keeps its limit, and exits 0 when done or left, 3 when it cannot run and 4 when it waits with no terminal | starting each chosen extraction |

What Forma lacks, and what `lgs` does:

| Missing in Forma | What `lgs` does |
|---|---|
| A requirement between two projects before the required one exposes an item (`link add` names an item) | a drop in the requiring project that says it, with the file or the reason it comes from, committed with git, also where git ignores its files; no link is made, and Planar's registry does not show it. The drop is `requires-<project>`; Forma takes no dot in a name, so a dot is written `-` and 8 characters of a digest of the project name follow |
| The cost an extraction ran up | gives each chosen extraction its share of the limit as `--max-cost`, and starts it once for a plan |
| A JSON answer of `project new` and `add`, with the project's ID | adds to a new project by its name, and lists all projects once after making them; the listing, and `project new` too, are slower the more projects there are |
| What an extraction would cost, before there is a project | its own estimate from the number and size of the repositories |
| Whether an extraction that exited 0 ended or was left with `q` | starts the next chosen one either way |
| Whether a project was extracted by a command you ran | keeps it chosen, and starts `forma extract` again, which asks for approval |

The repositories themselves are only read, with git, at `HEAD`: `config --get`,
`rev-parse`, `log`, `ls-tree` and `cat-file`, with no hook, filter or
`fsmonitor` and with `GIT_NO_LAZY_FETCH`.

### What a build reads and writes

Used by `lgs build` ([internal/build](../internal/build)). `lgs` reads no file
of Forma's. It imports none of Forma's code.

What a build reads was built and tested against Forma
`2eb7f779`. An older Forma has no `forma change`, and `lgs build`, `lgs repair`
and `lgs catch-up` refuse one without it, before anything is paid.

| Relied on | Used for |
|---|---|
| `forma units [--node N] [--at NAME=COMMIT]... [--spec UNIT]... <project>` writes nothing and prints one JSON object, `"forma":"units"`, `"version":1`: `project`, `graph`, `committed`, `repositories` (`name`, `path`, `head`, `base`, `from`, `left`, `last`, and `problem` on one that cannot be built from), `units` in the order of the plan (`unit`, `id`, `key`, `repository`, `path`, `language`, `waits`, `covers`, `evals` and `shared` with `method` and `commands`, `spec` for each unit asked, `built` with `state` `built`, `changed`, `undone`, `never`, or `unknown` for a unit in a repository that cannot be read or is not there), `selected`, `unowned`, `results`; or `refused` and `why` with exit 1, as for an `--at` commit that cannot be read | everything about the design, and what is built at a commit |
| `forma green --json <folder> [node]`: `green`, `graph`, `missing` (`errors`, `gaps`, `records`, `specs`); exit 1 with the answer when not green | whether anything may start |
| `built.commit` and `built.files` of a unit, and that the newest commit naming a unit is the unit | what a patch starts from, and what its builder is given |
| `head`, `base`, `from`, `last` of a repository and `built.commit` of a unit, with git's `merge-base` and `rev-list` | what a review reads: from where the build's branch left `head` to its tip, and the units committed in that; whether a recorded review read what is checked out; the units, by the `Forma-Unit` trailer of the branch's commits, that the design no longer has; what a branch owes, by the `Forma-Unit`, `Forma-Key` and `Forma-Finding` trailers of the commits in the history of each repository |
| `results` of `forma units`, with the graph it is of | the evals that fail on the final code or have no pass of it, and what the reviewer is told of each |
| `forma results <folder> <file>` | loading what was found; the builder writes the whole file, with what it keeps of the loaded one, as runner `lgs build` |
| `forma ask --commit --json <folder> -` with `name`, `text`, `about`, `options`, `recommend`, `undo`: writes a question and commits it alone, answers `id`; one of the same words that is there is the answer, and is committed if it is open and never was; leaves `graph` and the units' keys as they are | asking what a review leaves to the person |
| `forma change propose --project P -` with `name`, `text`, `undo`, `edits`, `message`: keeps a proposed change in one commit, without a drop, and changes nothing else; answers `proposal`; one of the same name that is there is the answer | proposing the change that settles a conflict. From a drop, a rejected change would make the drop new again |
| `forma query <folder> status` (`nodes` with `id`, `kind`, `name`) and `forma query <folder> record <id>` (`records` with `status`, `text`, `options`, `answer`, `notes`, `about`) | what was asked before, and what was decided. `about` has the IDs and the names of now. A proposal's is only what it writes, so all the units of its finding are read from the line `Unit IDs:` of the text, which `lgs` wrote: an ID outlives a rename |
| A question whose `about` names a node that is not there is an error of the graph | what was asked of a deleted unit cannot be lost: the person names another node in it first |
| `key` of a unit changes when its spec says something else, or that of a unit it requires, or when the placement gives it another repository, path or language, and not when a node's file has another form | whether a decision still holds. The name of a question also ends in the digest of these keys and that of the finding's title and detail, so what is asked of other specs has another name |
| `forma units` with `FORMA_HOME` naming a folder whose `projects/` holds a copy of the project: `id` and `key` of each unit, with no repository there | whether the specs of what was asked about say something else since it was decided, or asked while it is open: the keys at the commit that first holds the question or proposal with the status and `answer` it has now, against those of the last commit |
| A decision that `cites` a question (`ref`), as `forma change read` shows a decision's manifest | whether the change that follows from an answer was made, also of a question that `forma record <folder> <id> answered` closed without `--answer` |
| `forma change try` and `apply --project P -` with `edits`, `from` (`text`, `statements`), `text`, `undo`, `specs`, and for `try` `green`: the answer has `graph`, `specs` and `green`, and `apply` takes that `graph`, makes one commit and answers `applied`; the same request again answers `before`, with `changed_since` when a file it wrote changed since; exit 1 with `refused` and `why` when nothing is written | drafting and making that change. A spec that `try` names, that is not committed and is not what `apply` writes in a copy of the project stops it. Of the refusals, `edits` alone is answered with another draft, and `cut-short` alone may have written something |
| `forma change try` with `{}` answers `refused` `cut-short` while a change is half made and is not put back, else another refusal; a command that puts one back writes `forma: a change in <folder> was cut short: …` on stderr | stopping a build with Forma's words; telling the person |
| `forma ask --commit` and `change propose` commit what stands under the name in the same words, and refuse or leave it in other words | saying that a question is left uncommitted |
| `-h` of `units`, `green`, `results`, `ask` and `change apply` succeeds | refusing an older Forma |
| A project folder may hold files Forma does not know, in `legatus/`: Forma neither reads nor commits them, and `committed` of `forma units` is of `graph/` alone. Tried against a build of Forma with `project list`, `units`, `green`, `query`, `link list`, `lint`, `fmt`, `spec`, `drop` and `ask -h` | the [profile](running.md#the-profile), `legatus/profile.json` |

For the profile, a build also reads each repository with `symbolic-ref`,
`ls-tree`, `cat-file`, `rev-parse`, `rev-list` and `merge-base`, and writes
nothing there.
The profiles a run starts with are the text `profiles` of its input, which every
step that reads them is given.

### The commands of an eval

A build runs no command itself. For each eval that names one, the step
`build-copy` makes a working copy, the workflow runs each command there as a
step `centurion.check@1` of its own, `build-results` composes what they did and
`build-remove` takes the copy away.

- A command's step is tried once (`retry = { max_attempts = 1 }`): a second
  attempt would run in a folder where the first may still work. One that was
  lost, as with the daemon, is run again in a new copy, at most five times, and
  is not a failed attempt at the unit.
- A command is asked for with `output_bytes = 2000` and `output_keep = "end"`.
- A bare program name, or a path, is found on `PATH` by `lgs build` and given to
  the run as a whole path. A script of the repository, such as `./scripts/check`,
  is given as `<project>/<repository>:./scripts/check`, and `argv[0]` of the call
  is that whole entry. No command is a program called `lgs`: a bare word of a
  call is the granted program of that file name, and the run's own `lgs` is the
  one its steps are started by. A script entry is named by its whole text only.
- A command is asked for with `hold_folder = true`: it and Centurion hold a
  shared lock on the folder it works in. A copy is removed only under the exclusive lock on the same folder; when it is not free
  in a minute the copy is kept and named, and a later clean-up takes it.
- A command marked heavy holds a slot of the pool `heavy` for that command
  alone (`uses = { heavy = 1 }`).
- What a call that gives no result means is told by its code:

  | Code | What it says | What the workflow does |
  |---|---|---|
  | `spawn_failed`, `script_missing`, `script_outside_folder`, `script_not_executable`, `invalid_input`, `cwd_outside_worktree` | the command cannot start as the code has it | its eval fails, and the builder is told the code and Centurion's words |
  | `program_not_granted`, `env_not_granted`, `invalid_grant`, `capability_not_granted`, `exec_admission_refused` | the run may not start it | the unit ends at once; no builder is paid for it |
  | `deadline_over_ceiling`, `output_over_ceiling`, `capability_unavailable`, `worktree_missing`, `home_unavailable`, `folder_lock_failed`, `folder_in_use`, `folder_replaced`, `supervisor_error`, `termination_unconfirmed`, `cancelled`, `attempts_exhausted`, `attempt_timed_out`, `activity_timed_out`, `lease_expired`, `effect_outcome_unknown`, any other | nothing of the code | the command is lost and runs again in a new copy, at most five times |

- The profiles of the run are given only to the steps that read them
  (`build-plan`, `build-copy`, `build-record`): their text is read again at
  every step, against the run's instruction limit. `build-copy`, which is made
  for every eval, is given the commands of its repository's profile only.

The record of what is built is the commits of the branches `forma/build-<n>`,
numbered over all of a project's repositories. One commit is one unit, also
when it changes no file, and its message is, byte for byte, what `forma units`
reads back:

```
Build: <unit>

Forma-Unit: <unit ID>
Forma-Key: <key>
Forma-Tree: <tree the commit was made of>
Forma-Eval: <eval ID> <pass|skip>      (one line each)
Forma-Judged: "<Go-quoted file name>"  (one line each, sorted, no doubles)
Forma-Finding: "<Go-quoted title>"     (one line each, last; only on a patch)
```

A patch is one more commit of a unit: its key, a line for every eval, and a
`Forma-Finding` line for each finding of a review that it answers, at most 200
bytes of title. `forma units` skips that line, and takes the newest commit that
names a unit as the unit.

[testdata/contract/](../testdata/contract) holds one message, one answer of
`forma units` and two of `forma green` (green and not); Forma's repository holds
the same four files, and each side has a test that fails when its own side
changes.

## Planar

| Relied on | Used by | Status |
|---|---|---|
| `PLANAR_HOME` names its home | launcher, the steps of a run | Tried against a build |
| `planar project list --json` (optional): `projects` with `id`, `name`, `folder` and `requires` | `lgs repair --all`: a project Forma's list misses; `lgs .`: saying which new project the registry lacks | Tried against a build |
| `planar --version` | check | |
| `make dist` writes `dist/planar-aarch64-macos`, `-aarch64-linux-musl`, `-x86_64-linux-musl` and `dist/SHA256SUMS` | release | In planar 0.2.0 |
| `planar explorer` runs the program `PLANAR_EXPLORER`, its `explorer` setting or `PLANAR_INSTALLED_EXPLORER` names, in that order, and gives it `PLANAR_EXPLORER_PLANAR` | `lgs planar explorer` | Tried against a build |

Planar runs no service of its own.

## Planar Explorer

| Relied on | Used by | Status |
|---|---|---|
| `PLANAR_EXPLORER_PLANAR` and `PLANAR_EXPLORER_FORMA` name the programs it runs | launcher | Tried against a build |
| `npm ci && npm run build` makes `dist/src/main.js` and `dist/web/`, with no file needed outside them but `package.json` and the production packages | release | |
| Its arguments are `--port` and `--no-open` | passed unchanged | |
| The first port it listens on is the page's, on `127.0.0.1` | ps | |
| `SIGTERM`'s handler ends it and the Forma viewers it started | stop | |

The page has no control socket of its own.
[release/planar-explorer-control.cjs](../release/planar-explorer-control.cjs),
which its archive's launcher loads into the page's process, gives it the one
described below. It runs the page's `SIGTERM` handler for `stop` without
sending a signal, and takes `CTRN_CONTROL` out of the environment, so that
nothing the page starts listens there.

The launcher of `planar` in `bin/` sets `PLANAR_INSTALLED_EXPLORER` to
`<home>/bin/planar-explorer` when the install has it, and puts `bin/` first on
`PATH`, where a Planar from before that variable finds the page. The launcher of `planar-explorer` sets
`PLANAR_EXPLORER_PLANAR` and `PLANAR_EXPLORER_FORMA` to the launchers in `bin/`
and puts that folder first on `PATH`, where Forma looks for Planar. A value
already set wins.

## Centurion

| Relied on | Used by |
|---|---|
| `CENTURION_HOME` is its home, with `config.toml` | launcher, ps, stop |
| Forma runs the program `CENTURION`, its `centurion` setting or `FORMA_INSTALLED_CENTURION` names, in that order, and reads the database from `CENTURION_HOME` | Forma's launcher, which sets the last and the home; a Forma whose `config -h` fails knows only `CENTURION`, and is given that |
| The database is `[daemon] database` of `config.toml`, relative to the home, else `data/centurion.db`, unless `CENTURION_DATABASE` or `--database` says otherwise | ps, stop, migration |
| The daemon holds `flock` on `<database>.serve.lock` (its process ID inside) and `<database>.centuriond.lock` (`pid N (what)`); a run without a daemon holds the second | ps, stop, migration |
| `centurion --daemon join --json serve status` prints `{"served":false}` or `{"served":true,"daemon":{"pid","mode","reason","retires_in_ms","holds":[]}}`; `mode` is `on_demand` or `long_running`; `reason` is `within_cooldown` or `none` when idle | ps, stop, migration |
| `... run list` prints an array of the unfinished runs, each with `id` and `status` | stop, migration |
| Beside a daemon of another version `run list` is refused; the daemon answers `run.list` with `status` `live` on its socket, as `list` above reads it | stop |
| `config.toml` lists what a run may be granted as `[grant_folder."<label>"]` and `[grant_program."<label>"]` tables with an absolute `path`; a folder covers all below it, a program that file alone, both compared as the path resolves. A table also has `workflow` (`name@version`), `digest` and, when the workflow starts others, `children`, and holds only when all three match; a table without `workflow` and `digest` holds for nothing ([grants](https://github.com/locusipse/centurion/blob/main/docs/guides/grants.md)) | install, uninstall, check, starting work |
| `centurion workflow digest <folder> --json` opens no database and prints `"format":"centurion.workflow-digests.v1"` with `workflows`: `name` with the folder's prefix, `version`, `content_sha256`, `children_sha256` (empty when it starts none, or misses one) and `missing`, an array. `lgs` reads an answer that does not give each digest as 64 hexadecimal digits as none | install, check, the rehearsal of a build |
| `centurion grant carry --from <folder> --to <folder>` adds, for each approval of a workflow of exactly the first folder, the same path for the workflow of the same name in the second, prints `added …` for each approval added, `not carried: …` with the reason for each workflow it could not carry and `warning: …` on standard error for a workflow it could not read, all of which `lgs` shows, and exits 0 also when some or all were not carried. `centurion grant carry --help` prints a line of description and then `Usage: centurion grant carry `. An installed Centurion that answers without that line, as an older one does with its general help, is taken to hold no approval; one that fails to answer is not | update, starting work |
| `forma workflows --json` writes Forma's folder of workflows into Forma's home and prints `path` and `workflows`, each with its `name` and `files`: `path`, relative to the workflow's folder `<path>/<name without forma/>`, and the `sha256` of what Forma wrote there | install, update |
| A daemon holds an exclusive `flock` on `<database>.serve.lock`, a run without one on `<database>.centuriond.lock`; the store is `CENTURION_STORE`, else `<database stem>-store.db` | the copy of the database |
| In the `limits` of a bundle's `needs`, `{"from_input": "<field>"}` is filled from the start's input, a required string of its contract; a run started by another is refused when it needs a capability it is not given | starting work |
| `... serve stop` returns once the lock is free | stop, migration, uninstall |
| `centurion version` | check |
| A program that writes `config.toml` takes an exclusive `flock` on the folder that holds it, the folder of the file a link leads to, then reads, writes beside and renames; a link that leads nowhere is not written. `lgs` does so when it makes the file and when it lists or removes its tables, and Forma, Planar and `lgs` do so for their own settings files. A program or an editor that takes no lock can still overwrite a change | install, uninstall |
| `config.toml` lists folders as `[workflow_folder."<label>"]` tables with an absolute `path`; a folder declares its prefix in `workflows.json` ([workflow folders](https://github.com/locusipse/centurion/blob/main/docs/guides/workflow-folders.md)) | install, uninstall, check |
| `centurion workflow list --json` prints `centurion.workflows.v1`: `folders` with `entry` and `problems`, `workflows` with `name`, `path`, `entry` and `problems` | check, starting work |
| A command `centurion` does not know exits 2; another failure does not | telling an old Centurion from a `config.toml` it refuses |
| `centurion workflow install <prefix/name>` installs that workflow under its prefixed name; the socket starts installed ones only | starting work |

`serve stop` stops a busy daemon too, so `lgs stop` asks first and stops only
one that is `on_demand`, idle, unheld and has no unfinished run. A daemon says
`active_work` for about a second after its last work has ended (a `centurion
pool run`, for one), so `lgs stop` asks again for a few seconds before it gives
up. A daemon
started by hand does not say whether it is working and is left running.

### Starting and following work

By the [run contract](https://github.com/locusipse/centurion/blob/main/docs/run-contract.md),
on the daemon's socket `<database>.sock`, with the scope `local`
([internal/run](../internal/run)):

| Relied on | Used for |
|---|---|
| The database is `$CENTURION_DATABASE`, else as above | finding the daemon |
| `centuriond --database <database> serve --idle-exit 5m` serves it, holding `<database>.serve.lock` | starting the daemon |
| `welcome.ops` lists `run.start_bundle`, `run.follow`, `run.cancel`, `daemon.hold`, `centurion.run.get` and `centurion.gate.answer` | refusing an older daemon |
| `run.start_bundle` with `bundle`, `input`, `request_key` and `budget` (the members of the delivery profile); the same key and input give the same run | starting |
| `daemon.hold` keeps the daemon up while its connection is open | following |
| `centurion.run.get` (`centurion.run.v1`) and `run.follow` of each run in it, with sequences without gaps | following |
| `run.list` with `status` `completed` and `bundle.list`, which lists every installed version that is not retired, each with its own `definition_id`; a run's `result` | whether a build's branch was reviewed: a completed `legatus/review` run of the project whose `reviewed` is true, whose `tips` are the branches' tips and whose `scope` begins no later than the difference now does, or, for what is checked out, are in it and hold every built unit. Its `graph`, `findings`, `fix`, `evals_open` and `waits` say what is left to do, and are given to the next run as its input; the findings, `keys` and `tips` of the latest of this work, also when the tips are no longer the branches', are what the next review goes on from. `lgs` keeps no record of its own, so a run Centurion no longer holds counts for nothing |
| the same of completed `legatus/build-unit` runs, their `units`' `unit`, `state`, `commit`, `changed` and `at` | what a branch owes: a `changed` that is false settles that `commit` alone; a unit that `holds`, was `patched` or `built` was checked with every commit that its `at` holds |
| `turns` with `run_id` and `started_at_ms`; `centurion.run.get` of a turn's run gives its latest `step.key` and its own `turns` | naming the unit each model of a build works on |
| `result.result` is what the workflow finished with; a failure's `error.message` says why | the run screen |
| `centurion.gate.answer`; a repeated `request_key` is replayed; `already_answered` and `run_ended` | answering |
| `run.cancel` with `run_id` and `request_key` | `lgs follow --stop`, `lgs build --stop` |
| `centurion gate approve`, `reject` and `answer` take an interaction ID | the commands printed outside a terminal |
| `centurion.check@1` over a `process.exec` grant: a granted program's bare name, `stdin`, `env` names listed in `env.allow`, and `passed`, `stdout`, `stderr` | the steps of a repair, catch-up, onboarding or build: `lgs step <name>` |
| `process.exec` gives each root run an empty `HOME` of its own, sets `GIT_CONFIG_NOSYSTEM=1` and refuses a grant that names either | what the steps are [given](running.md#what-a-step-is-given) |
| `centurion.turn@1` over `turn.call` with `response_schema` and `max_budget_usd`; `workflow.children` with narrowed `grants`; `wf.gate`, whose answer has the reason | the model turns and approvals |
| A run starts at most 64 child runs | putting a large build's units in fewer of them |
| `centurion --daemon never --database D delivery start <name> --input J --key K --local --wait --json` runs in its own process up to a gate or the end; `gate approve <run> --local`; `workflow install` | a build's rehearsal |
| `workflow.children` of `legatus/build-draft@2`, `legatus/build-unit@8`, `legatus/review@5` and `legatus/assess-draft@3`; a bundle's version rises with every change to its files: `legatus/build` is at 12, `legatus/assess` at 4, `legatus/assess-draft` at 3, `legatus/build-draft` at 2, `legatus/build-unit` at 8, `legatus/review` at 5 | the drafts that follow from answers, the units, the patches and the reviews of a build, and the drafts of a profile |
| `centurion pool list --help` prints `Usage: centurion pool list `, and `delivery start --help` `Usage: centurion delivery start ` (a command Centurion does not know gets its own help, with status 0); a manifest's `pools` and `engine_version` `lua-5.5-v12`; `uses` of an activity, whose wait counts against no time limit of its attempt or its run | heavy commands waiting their turn |
| `pool.list` on the socket answers `pools`, each with `name`, `holders` and `waiters` (`run_id`, `label`, `waits_for_slot`); asked only when `welcome.ops` lists it | saying what a run waits for |
| `CENTURION_POOL_LEASE` and `CENTURION_POOL_DATABASE` in a step's environment, which the commands of its evals keep | a command that runs `centurion pool run` not waiting for its own step |
| A grant's `programs` may hold `<label>:./<path>`; `centurion.check@1` takes `output_bytes`, `output_keep`, `hold_folder` and `retry`; with `hold_folder` a command and Centurion hold a shared `flock` on the folder it works in; `script_missing`, `script_outside_folder` and `script_not_executable` as failure codes | the commands of an eval |
| `centurion eval --allow-program a/b:./c /dev/null/no` says `is not a directory or an eval file`, with any status; one that knows no script entry takes it for a path that is not there. It runs no eval | saying that a Centurion is too old to run a project's commands, before anything is paid |
| `workflow rehearse --help` prints `Usage: centurion workflow rehearse `: the first Centurion after 0.4.0, which reads a manifest's `needs`, `options`, `steps`, `gates` and `children`, fills the options' defaults and holds a result to `output_contract` | every workflow of `lgs`, and saying that an older Centurion is too old |
| `centurion workflow rehearse <folder>` runs a bundle's `rehearsal.json` with no model, and names what a case took that the manifest does not list | the tests of the workflows |
| `centurion version` prints `centurion <version>` first, which is what a daemon's `welcome` names in `server` | not starting a run on a daemon that an update left running |
| The engine says `a daemon is serving <database>; ...` when it will not migrate under a running daemon | showing that refusal, and `lgs stop centurion` |
| `forma workflows` writes `workflows/extract/bundle.json` into `FORMA_HOME`, with `schema_version` 2 | refusing an older Forma before `lgs .` proposes anything |
| `centurion eval` replays `testdata/<entry>_eval/recordings.jsonl` beside a bundle; a function of an eval's `checks` returns true or false | the evals of the model steps |
| An agent host is the program `CENTURION_CLAUDE` or `CENTURION_CODEX` names, else `claude` or `codex` on the daemon's `PATH` | checking before a start |

`lgs` checks for an agent host with its own environment. A daemon that was
already running may have another.

A daemon on a database named only by `CENTURION_DATABASE` or `--database`
belongs to no home and is not listed.

## The screen

What `lgs` alone asks ([internal/screen](../internal/screen)). Each command
runs when its section is shown, or on its key.

| Relied on | Used for |
|---|---|
| `forma project list --json`: `id`, `name`, `folder`, `repositories` with `name` and `path` (none when not on this machine); `[]`, never `null`, when there is none | Projects; naming what a run works on; marking the project of the current directory |
| The project of a directory is the one whose `folder` holds it, else the one with a repository at the `path` of the directory's git repository (a linked worktree's is its main repository, or the bare repository it belongs to). A repository that was moved or cloned again is marked only once `forma project list` gives its new `path` | marking it, without `forma link list`, which takes seconds longer |
| `forma project open <id>` shows the project on the terminal | `o` on a project |
| `planar map -h` succeeds with the help of `map` when there is one; a planar without it says `unknown subcommand`, or answers with its own help, whose first line is `planar`. `planar map` shows the map and writes nothing | `m` |
| Of a serving daemon: `welcome.ops` lists `run.list` and `bundle.list`; `run.list` with `status` `live`, `limit` and `after` (`runs` with `id`, `definition_id`, `root_run_id`, `status`, `input`, `created_at`, and `next`); `bundle.list` (`bundles` with `name`, `definition_id`; a retired bundle is not listed, and its runs are named from the home's records or counted); a run that waits for the person is `waiting_user` | Work |
| With no daemon: `centurion --database <database> --daemon never --json run list`, an array of the unfinished runs with the same fields, `[]` when there is none | Work |
| `run.list` with `status` `completed`, or with no daemon `run list --all`: the `result` of the latest `legatus/build` of a project, whose `waiting` names what it asked; `forma query` as [a build](#what-a-build-reads-and-writes) uses it, for those projects only | whether a project waits for a decision or can go on |
| A run's `input` names what it works on as `project`, `projects`, `folder` and `node` | Work |
| What `lgs ps` relies on | Services |

`lgs` starts no daemon to look, and runs `centurion run list` only when the
database exists, so none is made. These commands may write by themselves:
`forma project list` brings Forma's home and Planar's registry into agreement
when they differ; when forma finds a planar this can make files that were not
there, `planar.json` in Forma's home and Planar's database (`ledger.db` in its
home). A list the screen is still waiting for when you leave it is stopped. And
`centurion run list` opens the database, which SQLite may
add files beside, and brings an older database to the current schema.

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

## Settings

Used by `lgs config` ([internal/cli/config.go](../internal/cli/config.go)).
`lgs` opens no tool's settings file. `forma`, `planar` and `centurion` are each
asked for this; Centurion does not have it yet, and is named with the
`config.toml` to edit.

| Relied on | Used for |
|---|---|
| `<tool> config list --json` prints one object: `format` `config.v1`, `file`, `settings` with `name`, `kind`, `default`, `value`, `source` (`default`, `installed`, `file`, `env`), `env`, `installed_env` (where there is one), `allowed` (`choices`, `min`, `max`, `note`) and `widens` | the listing; a `planar` whose `source` is `file` is one `lgs .` does not override with `FORMA_PLANAR` |
| `<tool> config check --json` prints `format`, `file`, `problems` with `name`, `source`, `problem`, and `unknown`; exit 1 with the object when there is a problem | checking |
| `<tool> config set <name> <value>` writes a value it accepts and keeps the file's comments and unknown keys; a refused value changes nothing, exits 1 and says why, before anyone is asked | setting |
| `<tool> config unset <name>` removes the setting's line and keeps the rest; what is not set exits 0 and says so | returning to a default |
| For a setting that widens, `config set` and `unset` ask a person at a terminal, and with none changes nothing and exits 4 | with nobody there, `config` widens no run (a variable, a flag and an edit of the file are not gated); `lgs` then exits 8 and names its own command |
| A tool without `config` exits 2 or answers with no `config.v1` document; 2 means nothing else | naming a tool with no settings to show |

[testdata/contract/](../testdata/contract) holds one listing of Forma
(`forma-config.json`, Forma's `testdata/contract/config.json`) and one of Planar
(`planar-config.json`, Planar's `tests/cli/expected/config.json`), byte for byte.

## Centurion's plugin

`share/centurion` is in the Legatus home (`<home>/share/centurion`), not in
Centurion's home (`<home>/centurion`). A plugin marketplace is registered with
that path.

## Legatus's plugin

An install holds a marketplace in `<home>/share/legatus`
(`.claude-plugin/marketplace.json`) with one plugin,
`plugins/legatus`. `lgs` writes no host's settings; a person registers it.

| Relied on | Used for |
|---|---|
| `claude plugin marketplace add <folder>` and `claude plugin install legatus@legatus`; `claude plugin marketplace update legatus` and `claude plugin update legatus@legatus` take a new version over | the lines `install` and `update` print |
| `codex plugin marketplace add <folder>` and `codex plugin add legatus@legatus`; `add` again takes a new version over | the same |
| `lgs config list` and `check` with `--json`, `set`, `unset` and exit 8 | the plugin's skill ([plugins/legatus](../plugins/legatus/references/cli.md)) |

Raise the plugin's version in its three manifests when a file of it changes, or
a host keeps the copy it has.

## The control socket of a viewer

Offered by `forma serve`, Centurion Explorer and Planar Explorer, on the unix socket `CTRN_CONTROL`
names. One line in, one line of JSON out:

- `status` answers `{"pid","uptime_ms","retires_in_ms"}`; `retires_in_ms` is
  -1 while active and -2 with no timeout.
- `stop <its own pid>` shuts it down and answers. Another ID is ignored.

The launchers set it to `<home>/run/f<pid>.sock`, `e<pid>.sock` or
`p<pid>.sock` (Forma, Centurion Explorer, Planar Explorer), where `<pid>` is the
viewer's own. Planar Explorer's `status` also answers `url`, which `lgs ps`
shows when it is a port of `127.0.0.1`. `lgs` accepts an answer only with that ID. A
home too long for a unix socket path (103 bytes) gets no socket.

## An install under ~/.centurion

Offered by the earlier installer (`ctrn`); read by the migration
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
