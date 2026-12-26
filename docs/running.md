# Running work

Some `lgs` commands do their work as a run on Centurion. This page says what
they share; [internal/run](../internal/run) does it.

## The screen

`lgs` with no arguments, with standard input and output on a terminal (and
`TERM` not `dumb`), opens the screen. Elsewhere it prints help. With no
install it says how to install, and exits 1.

| Section (`Tab`) | Shows | Keys on a line |
|---|---|---|
| Projects | Forma's projects, with their folder and repositories; that of the current directory first, marked `here` | `o` opens it in Forma; `p` runs `lgs repair`, `u` runs `lgs catch-up`, each after a `y` |
| Work | The unfinished runs of Legatus's and Forma's workflows, those that wait for you first | `o` runs `lgs follow <run>` |
| Services | What `lgs ps` lists, a running Planar Explorer with its address | |
| Install | The release and component versions the install recorded. No network is asked | |

`m` opens Planar's map of projects (`planar map`). `Enter` moves to the detail
of a line, `r` reads again, `?` lists the keys and `q` leaves. `lgs handoff`
and `lgs .` need more than a key: a project's detail and an empty section name
the command to type.

Each section is read when it is shown, and waits at most five seconds for a
tool; one that fails is one line of its section. Forma's list takes longer the
more projects there are. Projects waits three seconds for it; at the opening,
only `q` works until then. After that one line says it is still reading,
above the list it showed before if there is one, whose projects are then marked
`old`; `r` shows the answer once it is there. Forma has a minute. Another program gets the terminal until it ends.
After a command of `lgs`, or a failure, what it wrote stays until you press
`Enter` (or `Ctrl-C`).

Opening, looking and leaving start no daemon and make no file
([what the tools asked do themselves](contracts.md#the-screen)). With no daemon
running, `centurion` reads the runs, and only those this home recorded can be
named: the others are one line, and `s` on it starts the daemon after a `y`. A
started daemon goes on with work that was cut short, which may call models.
With a daemon, a run whose bundle it no longer lists, such as a retired one, is
named from this home's records, and counted in one line when they do not have
it.

## Before anything starts

Each of these stops the command with one sentence saying what to do, and
changes nothing:

| Exit | When |
|---|---|
| 127 | A tool the work uses is not installed |
| 1 | The install is damaged, such as a missing program: `lgs install` puts it back |
| 4 | A tool is too old, or the running daemon is |
| 5 | Centurion does not list the work, lists it with a problem, or cannot list its workflows, as with a mistake in its `config.toml` |
| 6 | Centurion's daemon does not start or answer |
| 7 | An agent host (`claude` or `codex`) is not found |

A repair, a catch-up and `lgs .` also commit. With no identity for git to
commit with, they exit 1 before the run starts and before any model is paid
for. `lgs handoff` is refused by Forma's plan in the same case.

## What a step is given

Centurion gives each run an empty home, so a step reads nothing of yours by
itself: no `~/.gitconfig`, SSH key, credential helper or login. The command you
type reads what the steps need and puts it in the run's input:

- `PATH`, `TMPDIR` and `LEGATUS_HOME`.
- `FORMA_HOME` and `PLANAR_HOME`, as absolute paths: what you set, else the
  homes of the install, else `~/.forma` and `~/.planar`.
- `LGS_GIT`: the author and committer that `git var` gives outside every
  repository and in each folder the run works in, the path of your global
  ignore file (`core.excludesFile`, else `~/.config/git/ignore`) and
  `init.defaultBranch`. It also holds `GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL`,
  `GIT_COMMITTER_NAME` and `GIT_COMMITTER_EMAIL` when you set them; a step's
  git takes them over a repository's own settings, as yours does.
- For `lgs .`, `FORMA_PLANAR` when you set it.

A step writes `LGS_GIT` to a temporary file and names it as git's global
configuration, so a repository's own settings still win over it. Your other
global git settings are not read by a step, among them `safe.directory`,
`url.<base>.insteadOf`, `core.autocrlf`, `core.attributesFile`,
`init.templateDir` and filters such as Git LFS's: set one that a project folder
or repository needs in its own configuration. A new project has the identity and
ignore file found outside every repository; a conditional include for Forma's
home does not reach it. A `git` on `PATH` that needs your home to run, such as
a version manager's shim, does not work in a step.

## Starting

While a run does a piece of work, starting the same work again joins it. The
record of which run does what is in `work/` of the Legatus home; two starts at
once make one run. A run may last 24 hours, the time spent waiting for an
answer included. A joined run keeps the cost limit it was started with, and
the command prints that one.

## Following

In a terminal the command opens the run screen and stays while the run is
active. `q` leaves; the run goes on, and the command prints how to come back:

```sh
lgs follow <run>          # show it again
lgs follow --stop <run>   # stop it
```

Outside a terminal it prints the run's ID, plain progress lines and, for each
question, the command that answers it. It never answers by itself:

```sh
lgs centurion gate answer <id> <answer>
lgs centurion gate approve <id>
lgs centurion gate reject <id> --reason 'why'
```

The daemon is started when none runs and is held while a command follows. A
dropped connection or a restarted daemon loses no event. An answer whose reply
is lost is sent again and counted once.

## Repairing a link

A link of a Forma project points at nothing when the other project no longer
exposes the item: it was removed, replaced or split.

```sh
lgs repair              # the project of the current directory
lgs repair shop         # a project by name or ID
lgs repair --all        # every project
```

With no broken link it says so and starts nothing. A repair of projects that
a run already covers joins it. When a run covers only some of them, the command
names that run, starts nothing and exits 1.

Otherwise, for each one:

1. A model is given what the requiring node says of itself, the old name and
   what the other project exposes now, and proposes what replaces it: one item,
   several, or none.
2. Code checks that every proposed name is exposed now. A name that is not one
   plain line, such as one with a line break or a doubled space, cannot be
   proposed.
3. You see the old item, the proposed ones as they are at a named commit of
   the other project, why, and exactly what will change.
   Approve, reject, or reject with a reason to have another proposal.
4. Approved, a link is added for each proposed item, pinned if the old one
   was, and the old link is removed. All of it is committed in your project's
   folder, or none of it. The other project is not changed.

Each link is read again after an earlier one of the same run, so a repair that
commits in one project does not stop the repair of a project that requires it.
A commit made in the other project while the question is open stops the
repair. Forma does not show what an item takes, gives or fails, or what it
said before: look at the named commit for those.

The removal is a change set of Forma's, so the graph keeps a drop and an
accepted proposal that say what was done.

## Bringing a pinned project forward

```sh
lgs catch-up            # the project of the current directory
lgs catch-up shop       # a project by name or ID
```

With no pinned link behind it says so and starts nothing. When links are
behind or cannot be read, and none can be moved, it says why and exits 1.
Otherwise you see the other project's commit, the versions between, which of them change what the project uses, and one question
that covers everything: the fixes, when a model drafted some, and the links'
new records. Every new value is shown whole; a long old value is cut and says
so, and a draft too long to show whole is refused. As for a repair, a commit in
the other project stops it. Forma checks a draft on a copy before you see it. Approved, the
records move and the fixes are accepted, all or nothing.

When nothing the project uses has changed, no model is called. A link moves to
the other project's latest commit: there is no choice of an earlier version.

A draft may write a node's `intent`, `invariants`, `accept` and prose, and
only of a node whose link is touched.

## Projects from a folder of repositories

```sh
cd ~/src            # a folder that holds repositories and is in none
lgs .              # read them, propose projects, make what you approve
lgs . --max-cost 8 # spend at most 8 USD, extractions included (default 20)
```

Inside a repository `lgs .` is `forma .`; a repository that holds others opens
its own project, and says so. A folder with no repository to look at is an
error. When every repository is already in a project, no run starts, nothing is
spent, and the projects are listed.

1. The repositories are found and read, with no model: at most 4 folders down,
   no symbolic link followed, without worktrees, submodules, bare repositories
   and vendored or build folders. A repository inside another, such as a clone
   in a folder that the outer one ignores, is not taken: it is named as
   skipped. What is skipped is said. Build files are read at each repository's
   last commit and parsed, never run; one over 512 KB, or past the first 100 of
   a repository, is named and not read. A dependency of one repository on
   another is taken from them; one on anything outside the folder is not, and
   neither is one by a package name that several repositories have, which is
   said. A build file that cannot be parsed is named. No repository is
   written. [The forms read](#the-dependencies-that-are-read) are listed below.
2. A model proposes which of the repositories that are in no project form one,
   their names, and requirements no file states. Code checks the proposal: each
   repository once, no unknown name, no stated dependency dropped or turned
   round. An existing project may gain a repository. A turn takes only so much:
   in a large folder READMEs are shortened first, then some of each
   repository's dependencies and other facts are left out of what the model is
   given. The plan says what was left out and still keeps every dependency.
3. The plan is shown for approval: each project with its repositories, each
   requirement with the file it was read from or the reason it was judged,
   what will be written, an estimate of what extracting would cost and how it
   was made, and the limit. A long plan is shown in parts, each approved.
   Rejecting with a reason asks for another proposal, at most 3 in all.
4. You say which projects to extract now: `all`, `none`, numbers or names, with
   an optional `limit N` that lowers the limit. The rest are only registered.
   Nothing is written before this answer.
5. The projects are made with `forma project new` and `add`. A requirement is
   kept as a note (a drop) committed in the requiring project: Forma links to
   an item the other project exposes, and before an extraction there is none.
6. Each chosen project is extracted with `forma extract`, one after another, in
   the same terminal, with Forma's own approvals. Each is given its share of
   the limit as `--max-cost`. Outside a terminal, and after `lgs follow`, run
   the printed commands or `lgs .` again.

Forma's first extraction may ask you to add its workflow folder to Centurion's
`config.toml`; it prints the lines, and the extraction stays chosen until
`lgs .` can start it.

A project that cannot be made does not stop the others: it is listed with the
reason. `lgs .` again goes on from what is there, after a stop or a kill too,
with no project or note made twice; what was approved and not made is shown
again with no model turn. Before it reads, it waits for what still changes
projects, such as a command a killed step left, a few minutes at most. A plan starts each extraction once; a later plan that
chooses the project again starts it again. What was chosen and has not started
stays chosen, also when making the projects was cut short or its project could
not be made yet: the next question names it, and whatever you answer it keeps
its share, within the limit of the latest plan;
`--max-cost` lowers the shares so that together they are within it, and says so.
An extraction you ran yourself with a printed command stays chosen too: the
next `lgs .` in a terminal starts Forma again, and rejecting Forma's approval
takes it off. Two `lgs .` on one folder join one
run. One run takes at most 300 repositories, fewer when their paths are very
long; run `lgs .` again for the rest.
Forma makes a project more slowly the more projects there are, so a folder of
hundreds of repositories can take an hour or more. The plan is carried out in
steps of a few minutes, and each goes on where the one before it came; the run
screen says how many projects are made and at how many requirements the notes
were looked at. After a stop, `lgs .` goes on from there.
The record is in `work/onboard/` of the Legatus home.

### The dependencies that are read

Check the plan for any dependency that is stated in another way. A model may
propose it, marked as judged.

| File | Read |
|---|---|
| `go.mod`, `go.work` | `module`; `require` (not `// indirect`), `replace` and `use` |
| `package.json` | `name`; `dependencies`, `devDependencies`, `peerDependencies` and `optionalDependencies` by name, folder (`file:`, `link:`, `portal:`, `./`, `../`), Git URL, `owner/repository`, `npm:` alias or archive address; `resolutions` with a folder or address; `workspaces` |
| `Cargo.toml` | the package name; `workspace.members`; each table of dependencies with `path`, `git` and `package`; `patch` |
| `pyproject.toml` | the project name; `project.dependencies`, `project.optional-dependencies` and `dependency-groups`; the Poetry dependency tables; `tool.uv.sources` |
| `CMakeLists.txt`, `*.cmake` | `project`, `find_package`, `add_subdirectory`, and `GIT_REPOSITORY`, `URL` and `SOURCE_DIR` of `FetchContent_Declare` and `ExternalProject_Add` |
| `.gitmodules` at the root | each `url` |
| `build.zig.zon` | the name; each dependency's `.path` or `.url` |

Among what is not read are `overrides` in `package.json`, Cargo's `[replace]`
and a top-level `dependencies.name.path` key, and `build-system.requires` in
`pyproject.toml`.

## Handing a cluster over to be built

```sh
lgs handoff shelf                 # a node of the graph and all under it, by name or ID
lgs handoff shelf shop            # in a project named, from anywhere
lgs handoff shelf --max-cost 8    # the most the builds' model calls may cost in all
```

Forma builds; `lgs handoff` says whether the cluster is ready, plans the
builds, tries them and asks you to begin.

1. `forma green` decides. A cluster that is not green starts nothing and writes
   nothing: what is missing is listed in Forma's words, with the command that
   shows more, and the command exits 1. Green is a mechanical check; gaps that
   only a judgment finds are not checked. With nothing left to build it says so
   and starts no run.
2. A run plans: the units by wave and repository, the branch, and, where one
   `forma build` cannot hold the cluster (60 units, or a gate too long to
   show), several builds in order, each that of a node, each going on from the
   one before it. The largest node that fits is taken first, such as a system,
   and single units only for what no larger node covers. No model is called.
3. The dry run: each build is run with Forma's own build as `forma workflows`
   writes it, on Centurion, in a temporary home and database. `lgs` stands in
   for the `forma` program and for the model host, and no command of an eval
   runs. It shows that the build starts, reaches every wave and ends on this
   plan; it does not show that a model will succeed, or that a commit or an eval
   will pass. It costs nothing, is given 10 minutes a build, and removes its
   folder, also when the run is stopped. A dry run that fails stops the handoff
   and says which part failed. Planning and the dry run are run once more when
   the daemon dies during them.
4. One approval shows the cluster, the units, the branch, the dry run's result,
   the estimate and the limit. A long list of units is cut, and says so. Reject,
   with a reason or without, and nothing changes.
5. Approved, `forma build <project> --node <node> --max-cost <limit>` runs in
   your terminal for each build, and asks you once more, with the commands it
   runs as you, before it writes anything. Green and the graph are asked again
   before each. The next build starts only when every unit of the one before it
   was built; turning Forma's approval down, leaving its screen, a stop or a
   failed unit ends the handoff there. Outside a terminal the commands are
   printed; run them in order. Nothing is merged or pushed.

`lgs handoff` again goes on with an approved plan that is not all built, without
a second approval of `lgs`: it says what is built already and what may be spent
again, and Forma asks as before. A graph that changed since, or a `--max-cost`
above both the limit approved for the builds left and the `--max-cost` approved
before, is planned and approved again; one between the two is not used, and
`lgs` says so. Two at once on one cluster join one run, and `forma build` joins
a build that is active. The approved plan is in `work/handoff/` of the Legatus home.

The estimate is one model turn of the builder for each unit and, where evals need
a judge, one of the judge: the fewest a unit takes. Each is counted with the unit's
spec, the names of the repository's files and up to 60 KB of the files where the
unit goes, at the prices `lgs .` assumes. A builder is given files only when it
asks for them, in another turn. Nothing is fetched for it: a file of
a partial clone that is not on the machine is not counted. The limit is separate and is what is
enforced: 10 USD for each build, or with `--max-cost` that much in all, shared by
the estimates, at most 50 for a build. It is the limit of one run of each build,
which `forma build` enforces. A build that ends early and is run again has its
limit again, on top of what was spent: Forma has no command that says what was.
When some of the builds are done, `--max-cost` is shared by those left. Planning
a cluster of many units asks Forma once for each, several times over, and Forma
writes its cache, `.forma/view.sqlite`, in the project folder.

Forma's build needs what `forma build` needs: Forma's workflow folder listed in
Centurion's `config.toml`; it prints the lines when it is not.

## Cost

A model turn costs at most 1 US dollar and lasts at most 5 minutes. A broken
link takes at most 3 turns, and so does a catch-up's draft. The command prints
the most the run can cost before the first call; `--max-cost USD` lowers it,
and no turn starts past it. A failed turn that reports no cost counts as its
whole limit.

For `lgs .` a turn is also at most 1 USD and at most 3 are made; a turn that
fails without saying its cost is charged its whole limit.

## A change that is cut short

An apply writes down in `work/applying/` of the Legatus home what it is about
to change, before it changes it. A change that fails, or that is stopped, is
put back at once. One whose process was killed, as in a reboot or a crash, or
because it had not ended five seconds after a stop on a busy machine, is
put back by the next apply, `lgs repair` or `lgs catch-up` of that project,
which says so. What is not committed in the project's `graph/` then is kept in
`git stash list`. A commit that reads like the one the change was about to
make, but was not written down, may be yours: it is taken off with the change,
kept under `refs/lgs/removed/` and named in the message.

When the step that applies a change dies or runs out of time, the run fails and
says that the change was cut short: run the command again.

An apply commits, and puts back, only the nodes it edits or adds. What you
change in another node meanwhile stays as you left it, uncommitted. A node
folder that appears meanwhile counts as the change's own.

A file that git ignores in
`graph/` is committed only when the change wrote it: a new `node.json`,
`text.md`, `change.diff` or `report.json` of a node it edits or adds. Putting a
change back removes those too, with any other new ignored file in a node folder
the change added. When a file it would edit is ignored and in no commit, the
change is refused, because it could not be put back.

When another commit was made on top, or the folder is on
another branch, nothing is put back: the command names the record and the
commit to look at, and does nothing more with the project until the record is
deleted.

Centurion runs a step again when its daemon died during it. A change that was
already made is recorded in `work/applied/` and reported as made.

## What the model can do

Its turns have no tool. What the projects say is given to it as data, its
answer is checked by code and by Forma, and only your approval changes
anything. A summary shows text of a project on one line, and each name in
quotes, so it cannot pose as part of the question. An item whose old name is
not one plain line is shown with its ID.

## Exit

0 when the run finished or you left it; 1 when it failed, was stopped, the ID
is unknown, or nothing could be done now.
