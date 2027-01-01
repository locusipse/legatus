# Running work

Some `lgs` commands do their work as a run on Centurion. This page says what
they share; [internal/run](../internal/run) does it.

## The screen

`lgs` with no arguments, with standard input and output on a terminal (and
`TERM` not `dumb`), opens the screen. Elsewhere it prints help. With no
install it says how to install, and exits 1.

| Section (`Tab`) | Shows | Keys on a line |
|---|---|---|
| Projects | Forma's projects, with their folder and repositories; that of the current directory first, marked `here`. One whose last build [left you decisions](#what-you-decide) says `<n> to decide`, or `can go on` once you decided all | `o` opens it in Forma; `p` runs `lgs repair`, `u` runs `lgs catch-up`, `b` runs `lgs build`, each after a `y` |
| Work | The unfinished runs of Legatus's and Forma's workflows, those that wait for you first | `o` runs `lgs follow <run>` |
| Services | What `lgs ps` lists, a running Planar Explorer with its address | |
| Install | The release and component versions the install recorded. No network is asked | |

`m` opens Planar's map of projects (`planar map`). `Enter` moves to the detail
of a line, `r` reads again, `?` lists the keys and `q` leaves. `lgs build <node>`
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
| 4 | A tool is too old, or the running daemon is, or is of another version than the installed Centurion |
| 5 | Centurion does not list the work, lists it with a problem, or cannot list its workflows, as with a mistake in its `config.toml` |
| 6 | Centurion's daemon does not start or answer |
| 7 | An agent host (`claude` or `codex`) is not found |

`lgs build` also commits. With no identity for git to commit with, it exits 1
before the run starts and before any model is paid for. What Forma's commands
exit with is theirs ([short names](#short-names-for-formas-commands)).

## What you are asked to allow

A run works only in folders, and runs only programs, that Centurion's
`config.toml` lists for that exact workflow. The install lists those of the
release's workflows that `lgs` and `forma` start, Legatus's and Forma's
([what an install lists](install.md#what-an-install-lists-as-allowed)), so they
do not ask. Any other workflow, such as one of your own, waits at its start
until you approve what it names: `lgs follow <run>`, or `lgs centurion gate approve
<run>`, at a terminal. The approval holds for that workflow as it was then: a
changed one asks again. [An update](install.md#what-you-approved-after-an-update)
carries what you approved for Legatus's and Forma's workflows to the new
release.

Before a build starts, `lgs` says which programs and scripts the project's evals
run, that what you allow holds for the build on this machine, a program such as
`make` for every project and a script of a repository for its project only, and
how to take an allowance back: `lgs centurion grant list`, then `lgs centurion grant
remove <label>`.

## What a step is given

Centurion gives each run an empty home, so a step reads nothing of yours by
itself: no `~/.gitconfig`, SSH key, credential helper or login. The command you
type reads what the steps need and puts it in the run's input:

- `PATH`, `TMPDIR` and `LEGATUS_HOME`. For `lgs build`, `PATH` and `TMPDIR`
  are the daemon's, and it is given `GOCACHE`, `GOMODCACHE` and `RUSTUP_HOME`.
- `FORMA_HOME` and `PLANAR_HOME`, as absolute paths: what you set, else the
  homes of the install, else `~/.forma` and `~/.planar`.
- `LGS_GIT`: the author and committer that `git var` gives outside every
  repository and in each folder the run works in, the path of your global
  ignore file (`core.excludesFile`, else `~/.config/git/ignore`) and
  `init.defaultBranch`. It also holds `GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL`,
  `GIT_COMMITTER_NAME` and `GIT_COMMITTER_EMAIL` when you set them; a step's
  git takes them over a repository's own settings, as yours does.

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

The line under the run says which models work and which commands run, and for how
long. A command that waits for a slot is not among them: the line says what it
waits for.

**When Centurion is stopped** under a run that has not ended, as by `lgs
centurion serve stop`, also between two turns or while the run waits for you, the
screen does not start it again, which would take the work up and pay for it. It
says so, and how to end the run or go on; it goes on by itself once Centurion
runs. At a question it says only that an answer starts Centurion again, which it
does. After a crash the screen starts Centurion and goes on.

## Short names for Forma's commands

Repairing links, bringing pinned links forward and making projects of
repositories are Forma's work. `lgs` keeps its names for them and replaces
itself with `forma`, so what you see, the options and the exit status are
Forma's (`forma repair -h`, and its
[documents](https://github.com/locusipse/forma)).

| You type | Runs |
|---|---|
| `lgs repair [project] [options]` | `forma repair [--project <project>] [options]` |
| `lgs catch-up [project] [options]` | `forma catch-up [--project <project>] [options]` |
| `lgs .` in a repository | `forma .` |
| `lgs . [options] [folder]` elsewhere | `forma project onboard [options] [folder]`, with `--max-cost` from the `here.max_cost` setting when you set it and give none |
| `lgs new [--name N] [--max-cost USD] [--file FILE \| words...]` | `forma project start` with the same options |

`lgs new` passes what you type to Forma as it is, and Forma reads it: the words
are joined by one space, and a `-` alone, or no words with a pipe, is standard
input. Give a prompt that starts with a dash, or holds a word that does, in
quotes after `--`, with `--file`, or on standard input: without quotes, such a
word further on is read as an option.

`lgs new` ends with what comes next when Forma ended well: `lgs build`, or what
is open first, each with the command that helps. A
repository that `lgs new` itself made has no commit, and a build starts from one:
`lgs` makes it, with nothing in it and your git identity. A repository that was
there before is left as it is.

`FORMA_PLANAR` is set to the install's Planar, unless you set it or Forma's
settings file has a `planar` line. A Forma without the command is refused
before anything is made (exit 4): run `lgs update`.

`lgs` reads the arguments of the other three before anything starts, because a
run of an earlier `lgs` may go on before Forma sees them. It refuses, with exit
2, a flag the command does not have, a value that cannot be read (`--max-cost`
is at least 0.05), an empty word, a word that starts with a dash where a project
is meant, and a flag that would do nothing where it is given: `--max-cost` for
`lgs .` in a repository, which calls no model, or with `--run` or `--stop`. Of
`lgs new`, Forma refuses what it does not take before anything is made, and
`lgs` only an empty `--file`.

What changed from an earlier `lgs`, for scripts:

- The names and arguments are taken as before. Messages and exit codes are now
  Forma's: 0 done or left, 1 failed or stopped, 2 usage or I/O error, 3
  Centurion or Claude Code cannot be used, 4 waits for an answer and there is no
  terminal. Before, `lgs` used 4 to 7 for a tool that was too old or a host that
  was missing.
- `lgs .` no longer says that a repository holds others.
- The repository of a project made by onboarding starts on git's own default
  branch, not the one your `init.defaultBranch` names: Forma does not give it to
  its steps.
- `lgs` keeps no record of these runs, so with no daemon running its screen
  counts them in one line until you press `s`.
- The runs are of `forma/repair`, `forma/catch-up` and `forma/onboard`. A yes
  you gave to `legatus/repair`, `legatus/catch-up` or `legatus/onboard` does not
  carry to them: they are other workflows. An install allows them for the folder
  and program it installs, so there they ask nothing
  ([what you are asked to allow](#what-you-are-asked-to-allow)); with programs
  of your own they ask once.

### Runs started before the update

For one release, what an earlier `lgs` left open ends as it began. `lgs
repair`, `lgs catch-up` and `lgs . [folder]` come back to the open run of the
same project or folder, and `lgs follow <run>` shows any of them. Such a run
keeps the limit it was started with. `--stop` stops it; run the command again
to stop one that Forma started. `lgs repair --all` comes back to one open run
at a time: run it again for the other projects.

A change that a killed step left half made is put back by the next `lgs repair`
or `lgs catch-up` of its project. When it cannot be put back, only that project
is stopped: `lgs repair --all` then repairs the others one run at a time, names
the one it left and ends with 1; it takes no `--max-cost` then, which would not
hold over the runs together. `--stop` and `--run` always work.

A plan of projects that you approved and that was not carried out whole, or
extractions you chose and did not start, are finished by `lgs .` before it runs
Forma: Forma does not read that record.

## Building a design

```sh
lgs build                      # all of the project of the current directory
lgs build search               # a node and what it requires, by name or ID
lgs build search shop          # in a project named, from anywhere
lgs build shop                 # all of the project shop
lgs build --max-cost 8         # the most the model calls may cost, 0.05 to 50; unless given, build.max_cost or 10
lgs build --stop               # stop the project's build
```

With one argument, it is a project when Forma knows a project by it, and else a
node of the project of the current directory. To name a node that has a
project's name, give both.

Only units that are stale or were never built are built, and the branch is then
[reviewed](#the-review). `forma green` must
accept the node, or all of the design with no node: when it does not, `lgs`
says what is open and starts nothing. An open question is decided in Forma's
queue, which `forma` on the project shows; a missing or stale spec is written
with `forma spec`, which writes over the specs: while one holds what is not
committed, `lgs` names it and asks you to commit it or put it back instead. With
nothing to build it says so and starts no run, unless something is left to do:

- an answer of yours changes the design and the change is not made: it is
  [drafted](#what-you-decide) first;
- the build's branch has no review, or none of the design as it is now;
- its review found something to [patch](#fixing), or more than is kept;
- its review left something to you that is not asked in Forma yet, or that you
  have [decided](#what-you-decide) since;
- a patch was not [followed up](#what-a-branch-owes);
- evals did not pass or were not known to.

Asking again while a build of the project is under way joins it: it keeps the
node and the options it was started with, and says so when others are given. To
start over, `lgs build --stop` first. Leaving the screen does not stop it, and
`lgs follow <run>` shows a run again, also one that has ended. The progress
names the unit that each model at work is building or judging, the review, or
the unit it is patching.

No run is started for a design or a repository with changes that are not
committed, a repository git cannot commit in, a unit that cannot be built
where it is, or a limit under 1.05 USD in all. A repository that cannot be
read, such as a shallow clone, stops the builds of its units and of those that
require them, and no other.

### The profile

The commands a build runs are those the design's evals name. How long each may
take, and which of them are heavy, is data of the project: its profile. It is
one file, `legatus/profile.json` in the project's folder in Forma's home, never
in a repository. Forma does not read it.

A build whose evals name a command in a repository needs a profile of that
repository that is current. With none, or one that is out of date, `lgs build`
says so and first runs `legatus/assess`, a run of its own: a model reads the
build files at the commit that would be built and drafts the profile, code
checks it, and you approve it at a gate, or reject it with a reason for another
draft, three in all. Only then is the build planned and its own question asked.
Unless you approve, no build is started.

The drafts cost at most 3 USD a repository and are taken from `--max-cost`,
which is all that one `lgs build` spends: the build may then spend what is
left, and its question says so. They never get the last 1.05 USD, which a
build needs: a limit too small for both is refused before a model is called.
What a draft cost is known when its run has ended, and no build starts before.
Leaving with `q` stops nothing: answer what the run asks, then run `lgs build`
again. That command, or a later one that finds the run ended, takes what it cost
off its own limit, until one of them starts the build. A run that failed or was
stopped says no cost.

### What a build may run

Each command of an eval is a step of the run, and Centurion runs only what the
run was given: `lgs`, and the programs the commands of the project's design
name. The first time a project's build names one, Centurion asks you to allow
it, before anything is planned. [An update](install.md#what-you-approved-after-an-update)
carries your yes to the new build; you are asked again only for what it did not
hold, or for a build workflow you changed yourself. Your yes to a program holds
for every project: one already allowed for another project is not asked again.
A script of a repository is allowed for its project only.
A script of a repository, such as `./scripts/check`, is allowed by its path, for
that project and repository: it can change with each build, and runs as the
build left it. `claude` and `codex` cannot be a command.

A command may not run a program called `lgs`, by its name or a path, nor the
run's own `lgs` by a link: every run may start its own `lgs` without being
asked, it can run any command, and another of that name cannot be told from it.
Such a command starts no build. A build of `lgs` that the project itself makes is named
by its path in the repository, such as `./build/lgs`, and is asked about like any
script. What an allowed program or script itself starts is not looked at.

`lgs build` exits 0 when at least one unit passed, also when others failed: they
are listed as `Failed`. It exits 1 when no unit passed, or the build was stopped.

A design change the build accepts may name a program nobody allowed. The build
then ends, keeps what it built and says so; the next `lgs build` asks and goes
on.

Of what a command that did not pass wrote, the builder is given the end of
stdout and the end of stderr, up to 2,000 bytes of each, and is told when one
was cut. When that is more than a turn is given for several failed evals, each
has an equal share of it, its name and the end of its reason. A command that passes leaves as much in Centurion's history, which
Explorer shows too: a secret that a test prints stays there.

A command that cannot be started as the code has it, such as a script with no
`#!` line, fails its eval, and the builder is told why. A command may leave folders that let nothing be removed from them, as a module
cache does: they are made writable, inside the copy only, and removed. A copy
that still cannot be removed is left behind and named, and the unit goes on.
When a copy cannot be made at all, the unit fails and the message names the git
tree that holds what the builder wrote; git keeps it until its clean-up, two
weeks unless you set otherwise. A working copy that cannot be made is asked for again, five times in all, with
no turn of the builder; `lgs` makes and removes the copies of one repository one
at a time. A command whose end was
not seen, as when the daemon died, is run again in a new copy.

A command that leaves a process running in its folder, such as a server, makes
the build wait up to a minute each time it removes that copy and once more at
the end. The copy is kept and named; this can add several minutes to a build.

### Heavy commands

Commands the profile marks heavy wait for a slot of Centurion's pool `heavy`,
which every run on the machine shares, as does `centurion pool run`. The pool
has one slot unless Centurion's `config.toml` sets more under `[pools]`. So
two projects that build at once run their heavy commands one after the other,
and a light one is not held up.

- Each command is a step of the run, and a heavy one holds the slot for itself
  alone. Light commands wait for nothing.
- Waiting does not count against the time limit of the step or the run.
- The run screen says `waiting for a slot of the pool heavy` and who holds it.
  `lgs centurion pool list` shows everyone in line.
- A command that itself runs `centurion pool run` runs on its step's slot and
  does not wait, when the step holds one. Under a command not marked heavy it
  waits in line, the wait counts against the command's own limit, and the unit
  can fail with that limit: mark such a command heavy.
- Waiting and holding are the run's: a daemon killed while a heavy command runs
  leaves the command running and ends its hold on the slot, so other work of
  the pool may run beside it. The build waits for the first to end, as long as
  the command may take, before it runs it again. If something still works in
  the copy then, such as a server the command started, the build goes on in a
  new copy and says that the old command may still run.
- A Centurion with no pools is refused before anything starts.

```json
{
  "schema_version": 1,
  "profiles": [
    {
      "repository": "desk",
      "branch": "main",
      "commit": "<the commit it was made at>",
      "files": { "Makefile": "<git's hash of it>" },
      "commands": [
        { "argv": ["make"], "timeout_seconds": 600 },
        { "argv": ["make", "asan"], "heavy": true, "timeout_seconds": 3300 }
      ]
    }
  ]
}
```

- A command of the profile stands for every command that begins with its words;
  the one with the most words applies. A command no entry covers is light and
  has five minutes.
- A command is light unless it is marked `heavy`. A heavy one waits its turn:
  see [Heavy commands](#heavy-commands).
- `timeout_seconds` is from 1 to 14100, or 0 or absent for five minutes. A step
  of a build that runs commands ends after four hours, the making of its
  worktrees included, so the commands of one step share that: a unit's checks,
  and at the end of a build the commands of every unit whose results are
  recorded again. A run is admitted for 24 hours, not counting waits for a
  slot, which is the most Centurion allows.
- The profile is out of date when a file in `files` has another hash at the
  commit to be built. A change to any other file leaves it good.
- A build file that is added does not make it out of date: `lgs build` says in a
  line that one is there that was not there when the profile was drafted. To
  have it drafted again, add that file to the entry's `files` with an empty
  hash (`"CMakeLists.txt": ""`): the entry is then out of date, and stays until
  you approve a new one.
- It is kept for a repository and the branch you have checked out there, or the
  earlier build branch that a build goes on from. A branch with none uses that
  of another branch that was made at a commit of its history and whose files
  still match, the one made nearest, and `lgs build` names it. So a profile made
  on a sibling, or at a commit that was since amended, rebased or squashed away,
  does not count for a new branch: it has its own drafted.
- A branch's entry is the one of its name, also after an amend or a rebase:
  the files' hashes alone say whether it is out of date. So a name you use again
  takes the earlier branch's entry.
- A build branch's number is used again, and a detached HEAD has no name. Their
  entry is their own only while the commit it was made at is in their history.
  When a build goes on from a build branch, an entry whose commit your checkout
  already holds is that of an earlier branch of the same number. `lgs build`
  says when it uses a profile made for an earlier detached HEAD.
- It has to be current when the build starts: `lgs build` reads the
  repositories again after you approve a profile, and the plan checks once
  more. One that went out of date meanwhile stops the build, and the next
  `lgs build` drafts it.
- So after you merge a build branch that changed a build file, the branch you
  merged into has its profile drafted once more.
- You may edit the file. One that cannot be read, or has a key that is not
  known, stops the build and is not written over.
- `lgs` writes the file and does not commit it: commit it in the project's
  folder for it to travel with the project.
- A run keeps the profile it started with: it is part of the run's input, and
  another `lgs build` does not change it. When the build itself changes a file
  the profile was drawn from, the result says so, and a later build that starts
  from that code has it drafted again.
- A build that first drafts a change of the design takes the profiles before it
  drafts. When the change gives a repository that has none its first command,
  the change is made and committed and the run ends before the build's question:
  the next `lgs build` has the profile drafted, and asks for no change again.

### What happens

When you answered a question of an earlier build so that the design changes, the
run starts with that change: a model drafts it, a gate of its own shows it, and
once you accept it, it is applied and committed in the project's folder
([what you decide](#what-you-decide)). Without such an answer there is no draft
and no first gate.

1. The run plans, then rehearses: the same workflows against stand-ins, in a
   temporary home and database, with no model and no eval's command. A
   rehearsal that fails stops the run.
2. A gate shows the units in order, the repositories and the new branch, the
   commands the evals run, the rehearsal's result, what the models are likely to
   cost, the typical and the most one review can cost, and the most they may
   cost in all, reviews and rounds of fixing included, with what a round
   typically costs. Until you approve, nothing is written in a repository, and
   no model is called but for the draft above and that of a [profile](#the-profile).
3. Units that do not require each other are built at the same time, four at
   most. Each has a detached worktree under `work/builds/` of the Legatus home.
   The number is the default of the option `at_once` of `legatus/build`, as
   three attempts and two rounds of fixing are of `attempts` and `fix_rounds`;
   `lgs` sets no option.
4. The builder is a model with no tool. It is given the unit's spec, the names
   of the repository's files and the files it asks for, and answers with files
   to write; `lgs` writes them, in that worktree only, through no link and into
   no `.git`. It is not given the code of the units the unit requires.
5. The commands the evals name run on the result, the commands of one eval in a
   fresh worktree. The other evals go to a judge, a separate model that reads and writes
   nothing; a pass with no evidence is a fail.
6. A unit with no failing eval is one commit, `Build: <unit>`. One that fails
   goes back to the builder, three attempts in all. A unit that keeps failing
   stops the units that require it, and no other; so does one whose step fails. A unit whose commit would
   undo what another built is not committed, and when the branch has moved
   since the commands ran, they run again first.
7. The commands of the units built before run again on the branch, the results
   are loaded into Forma (`forma results`), and the worktrees are removed.
8. When every unit of the run is built, the branch is [reviewed](#the-review),
   and what the review finds the code to break is [patched](#fixing).
9. What the design has to say is asked in Forma, after the last commit of the
   run. While anything there waits for you the run ends **waiting**, and the
   branch is not ready to merge ([what you decide](#what-you-decide)).

The branch is `forma/build-<n>`, from your `HEAD`, or from an earlier build
branch that holds it. Your checkout and your branches are not touched, and
nothing is merged, pushed or deleted. Merge a build branch; do not squash it: the
commits are the record of what was built
([format](contracts.md#what-a-build-reads-and-writes)).

### The review

A reviewer is a model of its own, which wrote none of the code and is told only
its task. It is given the difference of the build's branches from where they
left what you have checked out, with all units on them, not only this run's;
those units' specs; and what their evals gave. It has no tool: it names files,
or a unit's spec, to open, and `lgs` reads them with git from the reviewed
commit, never from the disk. A path that is absolute, has `..`, goes through a
link or is not in that commit is refused, and the reviewer is told. No step of
the review writes a repository, runs a command of the project or makes a commit.

It answers findings: the units each names, whether it blocks, what shows it, and
for code that breaks a spec, the line it breaks and a short plan of the patch. `lgs`, not the reviewer, says
what a finding is:

| A finding that | counts as |
|---|---|
| names one unit and quotes words that are in that unit's spec | the code breaks its spec |
| names one unit, with no quote or one that does not count, or names a unit the review does not hold | about the design |
| names more than one unit | between units; when it blocks, a second look says which of the two it is |

A **second look** is a model that did not make the finding, with no tool. It is
given the finding, the specs of its units and up to 60 KB of their files from
the reviewed commit, and may ask once for others. It says that the code of one
unit breaks a line of its spec, that no spec says which is right (a gap), or
that the specs cannot both hold (a conflict). `lgs` checks the line: one that is
not in that unit's spec makes it a gap, and so does an answer that is lost or
cannot be used. Code is [patched](#fixing); a gap or a conflict is
[asked](#what-you-decide). A blocking finding about the design of one unit is
looked at too, only to word what you are asked. Four findings of a review are
looked at; the others are asked in fixed words.

A quote counts when it has 12 letters and digits or more and is whole words of
one line or paragraph of the spec, a list item or a table row by itself. White
space may differ, and one pair of quotation marks or backticks around it is
dropped. A heading or the ruling of a table is no quote.

The result lists the blocking findings first, then the others. The branch is
**ready** to merge only when the review completed, no finding is blocking, no
eval of a built unit fails, every eval that is a command has a recorded pass of
this design on the reviewed code, and nothing was left unseen: all that was left
out of the task was opened in whole by the reviewer. Else the result says why. A
judged eval with no pass of the code as it is, as after a later change to what
it judged, and an eval that cannot be run are named in the result: no command
runs them. Only a blocking finding about code is [patched](#fixing); another
blocking one is [yours to decide](#what-you-decide), and the rest are reported.

A repository whose checkout is on a build branch, or detached at the tip of one,
holds that build already, which is not read, also when a newer build on top of
it is: the result names the repository and the branch is not ready. A branch
that only holds units the design no longer has is not reviewed, and `lgs build`
says so.

A review takes at most 4 turns, is given at most 100 KB each of the difference,
the specs and the evals, failed evals first, may open at most 100 KB over all
its turns, and costs at most 3 USD, the second looks included. A second look
costs at most 0.50 USD a turn. What `lgs` gives a turn is also kept under
1 MB as it is written, by leaving more out. What did not fit is named to the
reviewer, which may open the files and specs, and the result says what it was
not shown; an eval left out cannot be opened. Findings that come with a last
request for files are kept, and what was asked for counts as not shown. The
reviewer and the result are told of units whose code is on the branch and that
the design no longer has.

With nothing to build, the run first does what ends a build, so that the results
are of the code and the design as they are: it runs the commands of the evals,
which the question lists, and records the results. This calls no model.

There is no review when a unit failed, was blocked or was not paid for, when the
results of the evals could not be recorded, which the result says with the
reason, or when what is left of the limit is less than the review typically
costs. The next `lgs build` tries again. A review
that does not complete, because a turn was lost twice, its answer was not valid,
or it ran out of turns or money, leaves the branch **built, not reviewed**, and
the next `lgs build` does only the review, after its own question. A branch
counts as reviewed when Centurion holds a completed review run of this design
that read the same commit of each repository and began no later: a review of
part of a branch does not count for the whole, and a review of an earlier design
does not count, nor does one that does not say which design it was of. `lgs
build` then says which of the two it is, names the units it read that the design
no longer has, and offers a new review.

A reviewed branch's findings are said again and no model is called, unless there
is something left to do:

- With a finding to patch, the run asks once and [patches](#fixing) without
  making that review again. The question names the findings that were tried
  before, with why they were not fixed; approving the run tries them again.
- With an eval that did not pass or was not known to, the run asks once, since
  commands run, checks the evals again with no reviewer and no model, and says
  the verdict that follows from the recorded findings and the new results.
- With a finding that is yours to decide and was not asked in Forma, or that you
  turned down since, the run says the verdict again without it, or asks it. No
  model is called.
- With a patch that was [not followed up](#fixing), the run checks what requires
  the unit.

A review keeps 40 findings, the blocking first. When it found more that block and
none of those kept blocks any more, the branch is reviewed again: what was not
kept is never taken as gone.

The verdict of a recorded review is of the commits it read, and nothing is
patched from it for others. When a repository the question names has others by
the time they are used, as after a commit made while the question waited,
nothing is patched, the branch is not ready, and the next `lgs build` reviews
it. The reviews of an older version of the review
bundle count; those of a version retired by hand with `centurion bundle retire`
do not.

### What a branch owes

A branch owes the blocking findings that no completed review has found gone,
and the patches that are not followed up. It owes them until they leave, in this
run or a later one, and it is **ready** only when it owes nothing and the rules
[above](#the-review) hold. `lgs` tells what is owed from the latest completed
review of this work, also when its commits were rewritten since, the commits of
every repository of the project, merged ones included, and what the recorded
runs did to units. A finding leaves when:

- a patch of it is on the branch and the next completed review does not have it.
  Of two findings with one title in one unit, a commit answers them only when it
  names the title twice; else both stay;
- the design of a unit it names has changed;
- the units it names, and those that require them, are merged;
- a person has committed since, and the next reviewer, who is given the finding
  with its ID, names that ID as gone. A rewritten history counts as such a
  commit. No reviewer is asked of a finding whose repositories are all merged,
  since it could not look: the result says how that finding can leave;
- you [turned it down](#what-you-decide).

It also owes what was asked in Forma about its units and is not decided, or
whose change is not made, until the units and those that require them are
merged. A rename changes nothing of that. When a unit that was asked about is
deleted, Forma has you name another node in the question first; the question is
then owed by every branch until it is [settled](#what-you-decide), also by hand.

A patch is a commit of a unit after the one that built it. It leaves when the
judge said of that very commit that what the unit gives did not change, when
every unit that requires the patched one had its evals pass on it, when the
unit's design changed, or when the patch and what requires it are merged. Every
other review keeps what is owed, whatever it says.

Merging is what ends the rest: what is merged owes nothing by itself. It is
still owed while a unit that requires it is on a branch that is not merged.

A branch that what you have checked out already holds, because it is checked out
or merged, is not reviewed. When that is all of the work, `lgs build` says the
recorded review of that build, or that none is recorded and how to get one:
check out the commit its branch started from, then run `lgs build`.

### Fixing

A finding is patched when it blocks and is about code: it names one unit and
quotes a line that is in that unit's spec, by the reviewer or a second look.

A unit that a blocking finding about the design names keeps its commits and is
not patched, also not for its code or because a unit it requires changed. What
is found of its code stays owed, and is patched by the `lgs build` after you
[decided](#what-you-decide). A finding about the design that names no unit holds
back none.

- One patch takes all such findings of a unit, ten at most. Units are patched in
  the plan's order, those that do not require each other at the same time. A
  unit on the branch may be patched also when this run did not build it.
- The builder of the patch has no tool. It is given the unit's spec, its code as
  it is, as far as it fits, and each finding with the quoted line and the
  reviewer's plan, and is told to change only what they need. It may answer that
  the finding or the plan is wrong: then nothing is written.
- The unit's evals and its judge check the patch as in a build, with three
  attempts. A patch that does not pass leaves the unit's earlier commit as it
  is, and the finding is reported as not fixed.
- A blocking finding that was not patched, because it is yours to decide,
  the builder declined it, the patch failed or there was no money or round left
  for it, [stays owed](#what-a-branch-owes). A finding that was
  declined or failed is not tried again in the same run.
- A patch is one more commit of the unit, with a line for every eval and one
  `Forma-Finding` line for each finding. Whether the finding is gone, the next
  review says.
- When something requires the patched unit, the judge is shown the files the
  patch changed, before and after, and says whether what the unit gives to
  others changed. Anything but a clear no counts as yes, as does a change too
  large to be shown. Then the evals of the units that require it directly run
  again. One that fails is patched with what failed, and the same holds for
  those that require it. One that cannot be mended keeps the branch from being
  ready.
- Then the last step of a build records the results, and the branch is reviewed
  again. The last step runs the commands of every unit built before the tip,
  whatever the judge answered: it is the check of the whole, and only records.
- A run has at most two rounds, so at most three reviews. 1 USD is held back
  from the patches for the review after them, as for the first one. A low limit
  patches fewer units in a round, and no round is started when what is left does
  not pay for a patch besides that. A limit under 1.05 USD patches nothing, and
  `lgs build` says so without asking. A branch whose last patch was not reviewed
  is built, not reviewed, and not ready.
- With nothing to build, patches go to a new branch `forma/build-<n+1>`, made
  only when there is one to commit.
- A build stopped, or its daemon killed, in a patch or a review loses no commit,
  and `lgs build` goes on.
- A patch that was not [followed up](#what-a-branch-owes), as after a stop, a
  killed daemon, the cost limit or a judge that gave no verdict twice, is
  followed up first by the next `lgs build`: the judge says whether what the
  unit gives changed, unless a recorded run already found that it did or there
  are two such patches, and if so the evals of all units that require it run
  again. Until then the branch is not ready. A run retired from Centurion's
  records is asked about again.
- A patch is not started on a branch that you have checked out.

### What you decide

Nothing patches a blocking finding about what the design has to say. At the end
of the run, after the rounds of fixing and once the last review completed, `lgs`
asks you in Forma:

- a gap is an open question about the units, with options, a recommendation and
  what it costs to undo;
- a conflict that one change of the design settles is a proposed change, and
  another is a question.

A question always has the option "Leave the design as it is: the finding is
turned down." Its text names the finding, the units and the commit it was found
at. Each is a commit of its own in the project's folder, which Forma makes; what
you have not committed there stays as it is, also what you wrote into an open
question. A run that is cut short asks nothing twice. What such a run wrote and
did not commit, when it is asked now in other words, stays as it is: the run says
so beside the decision, and you commit it.

The run then ends **waiting**: it names each decision and the commands that make
it, and the branch is not ready to merge. The command exits 0, and the result's
`state` is `waiting`. Decide in Forma's queue, which `lgs forma` on the project
shows, or with the commands. The queue commits what you answer; after a command,
commit the record, or give the command `--commit`. After
you accept a change, commit or put back what you changed under
`generated/specs`, which the next command writes over, then run `lgs forma spec`
and commit the specs. Until all are
decided the design is not green, and `lgs build` lists them; a node that they
are not about, and that requires none of their units, still builds. The screen
says when a project waits for you and when it can go on.

Then run `lgs build` again:

- **Turned down**: you chose to leave the design, or rejected the change. The
  finding blocks nothing and is listed as turned down before. The next reviewer
  is given your decisions about the units it reads, with your note on a rejected
  change, and names the one a finding repeats. That counts only for the same
  units, and while their specs say what they said when you decided: `lgs`
  compares Forma's keys of the units with those at the commit that holds your
  decision. When one says something else, also of a unit they require, the finding
  blocks and you are asked anew; a node's file in another form is no change. A new
  name of a unit or of what is above it is in its spec, so that counts as one, and
  so does moving the unit in the placement: another repository, path or language. A
  finding that the code breaks a line of a spec is never turned down this way: a
  design that stays as it is still binds.
- **A change accepted**: its units are stale. They are built again and the whole
  branch is reviewed.
- **Any other answer**: before anything is planned, a model with no tool drafts
  the change of the design that follows. This holds for every answered question
  of the units being built, also one that `lgs` did not ask, such as one of
  Forma's intake; one that a decision already cites is left alone. A draft
  follows five answers, the oldest first, and says how many wait. A build makes
  three drafts at most, a refused or rejected one among them: run `lgs build`
  again for what is left, which the end of the run names. An answer that cannot
  be shown whole is named before anything is drafted, and is settled by hand. The draft writes no missing check:
  a design with a gap is refused before anything is drafted. Forma tries it, and you see it and
  accept it. Forma then makes it in one commit, with a decision that cites the
  question and with the specs. A spec it would write that is not committed, and
  holds something else than it would write, stops it: commit or restore it. What
  the decisions themselves write is looked at before a model drafts, the rest
  with the draft. A stop that comes while Forma makes the change does not undo
  it: `lgs build --stop` waits for it, and names the commit of each such change
  that the build made, also one made just before. A reason with a
  rejection asks for another draft. A draft that Forma refuses for its edits is
  drafted again; any other refusal ends the run with Forma's words. When you do
  not accept one, nothing is
  built, and the next `lgs build` drafts again. After it the run plans and asks
  its own question. Drafting takes at most three turns of 0.50 USD, inside the
  limit; what it typically costs is printed before the run starts. A node over
  20 KB, or past 100 KB in all, is not given to the model and not edited: the
  question names it, and the decision alone is made for it. `lgs build <node>`
  drafts only for the answers about its units, and names the others: a build
  without a node drafts for all.

Forma answers a question once. What no command does any more, you write in the
project's folder, and `lgs build` goes on from it. It prints these with the
question's ID:

- **No option was given**, as by `lgs forma record <folder> <question> answered`
  without `--answer`: nothing is decided, and the branch is not ready. Write the
  option, word for word, as `"answer"` in `graph/<question's ID>/node.json`, run
  `lgs forma fmt` and commit it.
- **You think better of an answer** whose change is not made: write the other
  option there. The one that leaves the design turns the finding down.
- **No draft is good**: change the design yourself. Add a decision about the
  units whose `cites` holds `{"ref": "<question's ID>"}`, edit what else needs it,
  run `lgs forma spec`, which writes over the specs, and commit it all. The
  question then counts as followed.

### What runs on your machine

**The evals' commands run code a model wrote, as you, with your files and your
network, and with no sandbox.** `make test` runs whatever Makefile and tests the
builder wrote. Read the commands at the gate; none runs that it does not show.
One with a character that is not printed is shown quoted.
Their `HOME` is the run's own, empty at its start, and they get no variable
whose name starts with `FORMA_`, `LEGATUS_`, `LGS_`, `CENTURION_`, `PLANAR_`,
`ANTHROPIC_`, `CLAUDE_`, `OPENAI_`, `CODEX_` or `GIT_`, apart from
`GIT_CONFIG_NOSYSTEM`, `CENTURION_POOL_LEASE` and `CENTURION_POOL_DATABASE`,
which let a `centurion pool run` use the command's slot. Each has five minutes,
or the time the [profile](#the-profile) gives it. A command that outlives its
run, as when the daemon is killed, is not ended. It is run again in another
worktree, and the first is removed only once nothing works there.

### Limits

- A model turn costs at most 1 USD and takes at most ten minutes. A turn that
  reports no cost counts as its whole limit. The estimate at the gate is one
  turn of the builder and, where evals need one, one of the judge for each unit,
  and the review's difference, specs and evals read once with a second look at one
  finding; a review alone is
  estimated as that. A round of fixing is estimated as the average patch of a
  unit and one more review. The limit is what is enforced. A build that stops at it
  keeps what it committed, names the units it left, and `lgs build` again goes
  on with its own limit.
- A turn of the builder or the judge is given at most 40 KB of spec and 60 KB
  of files; the reviewer's limits are under [The review](#the-review). A file
  over 40 KB is not given to any of them, and not written over.
- 1 USD of the limit is always held back from the units for the review: a turn
  at its whole limit. A low limit builds fewer units in a run: the gate says so,
  and the next `lgs build` builds the rest and then reviews. A limit under 1.05
  USD builds nothing, and `lgs build` says so without asking.
- The gate holds 16 KB. When it cannot show every command and unit, nothing is
  asked: name a smaller node. With a node, when only the commands of units
  outside it do not fit, those are not run again and are recorded as skipped.
- A build of more than 48 units is still one run, one branch and one question.
  Centurion gives a run at most 64 child runs, so units are then built several
  to a child run: each wave of units that can be built at once has an equal part
  of 48 child runs. With more than 48 waves, units are built one at a time. The
  rest are for the reviews and the rounds of fixing, whose units are put
  together in the same way.
- The rehearsal has ten minutes.
- A run ends a day after it started, time at the gate included.
- A build that is stopped with nobody looking leaves its worktrees until the
  next `lgs build` of the project records what it committed and removes them.

## Cost

This section is of `lgs repair`, `lgs catch-up` and `lgs .`; the limits of
`lgs build` are [its own](#limits). A model turn costs at most 1 US dollar and
lasts at most 5 minutes. A broken
link takes at most 3 turns, and so does a catch-up's draft. The command prints
the most the run can cost before the first call; `--max-cost USD` lowers it,
and no turn starts past it. A failed turn that reports no cost counts as its
whole limit.

For `lgs .` a turn is also at most 1 USD and at most 3 are made; a turn that
fails without saying its cost is charged its whole limit.

## A change that is cut short

The change of the design that follows from an answer in a build is Forma's,
which makes it whole or not at all: the next `forma` command ends one that was
cut short. `lgs build`, `lgs repair` and `lgs catch-up` say when Forma has put
one back on the way. When Forma cannot, as when you have edited a file of it
since, `lgs build` starts nothing and shows Forma's words, which say the way out:
do not write the specs over your edit before you have followed it. What follows is of the applies of `lgs repair` and `lgs catch-up`,
and of what an earlier `lgs build` left half made.

An apply writes down in `work/applying/` of the Legatus home what it is about to
change, before it changes it. A change that fails, or that is stopped, is put
back at once. One whose process was killed, as in a reboot or a crash, or
because it had not ended five seconds after a stop on a busy machine, is put
back by the next apply, `lgs repair`, `lgs catch-up` or `lgs build` of that
project, which says so. When the change was made and only its specs were not
written, they are written and committed then, from the design as it is committed:
nothing of yours that is not committed goes into them. When you changed one of
the same files and did not commit it, `lgs` names it and stops: commit or
restore it, and run the command again. What is not committed in the
project's `graph/` then is kept in `git stash list`. A commit that reads like
the one the change was about to make, but was not written down, may be yours: it
is taken off with the change, kept under `refs/lgs/removed/` and named in the
message.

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

Its turns have no tool. What the projects say is given to it as data, its answer
is checked by code and by Forma, and only your approval changes anything. A
build's reviewer can have files of the reviewed commit read to it ([the
review](#the-review)); it can change nothing. What the reviewer writes reaches
the builder of a patch as data, and that builder writes only as a build's does. A summary shows text of a project
on one line, and each name in quotes, so it cannot pose as part of the question.
An item whose old name is not one plain line is shown with its ID.

## Exit

0 when the run finished or you left it; 1 when it failed, was stopped, the ID
is unknown, or nothing could be done now.
