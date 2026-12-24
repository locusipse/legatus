# Running work

Some `lgts` commands do their work as a run on Centurion. This page says what
they share; [internal/run](../internal/run) does it.

## Before anything starts

Each of these stops the command with one sentence saying what to do, and
changes nothing:

| Exit | When |
|---|---|
| 127 | A tool the work uses is not installed |
| 1 | The install is damaged, such as a missing program: `lgts install` puts it back |
| 4 | A tool is too old, or the running daemon is |
| 5 | Centurion does not list the work, lists it with a problem, or cannot list its workflows, as with a mistake in its `config.toml` |
| 6 | Centurion's daemon does not start or answer |
| 7 | An agent host (`claude` or `codex`) is not found |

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
lgts follow <run>          # show it again
lgts follow --stop <run>   # stop it
```

Outside a terminal it prints the run's ID, plain progress lines and, for each
question, the command that answers it. It never answers by itself:

```sh
lgts centurion gate answer <id> <answer>
lgts centurion gate approve <id>
lgts centurion gate reject <id> --reason 'why'
```

The daemon is started when none runs and is held while a command follows. A
dropped connection or a restarted daemon loses no event. An answer whose reply
is lost is sent again and counted once.

## Repairing a link

A link of a Forma project points at nothing when the other project no longer
exposes the item: it was removed, replaced or split.

```sh
lgts repair              # the project of the current directory
lgts repair shop         # a project by name or ID
lgts repair --all        # every project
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
lgts catch-up            # the project of the current directory
lgts catch-up shop       # a project by name or ID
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

## Cost

A model turn costs at most 1 US dollar and lasts at most 5 minutes. A broken
link takes at most 3 turns, and so does a catch-up's draft. The command prints
the most the run can cost before the first call; `--max-cost USD` lowers it,
and no turn starts past it. A failed turn that reports no cost counts as its
whole limit.

## A change that is cut short

An apply writes down in `work/applying/` of the Legatus home what it is about
to change, before it changes it. A change that fails, or that is stopped, is
put back at once. One whose process was killed, as in a reboot or a crash, is
put back by the next apply, `lgts repair` or `lgts catch-up` of that project,
which says so. What is not committed in the project's `graph/` then is kept in
`git stash list`. A commit that reads like the one the change was about to
make, but was not written down, may be yours: it is taken off with the change,
kept under `refs/lgts/removed/` and named in the message.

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
