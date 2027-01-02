package install

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/rejoin"
	"github.com/locusipse/legatus/internal/release"
	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/textual"
	"github.com/locusipse/legatus/internal/tool"
)

const noDaemon = "Centurion's background service cannot start"

// listedRuns is how many unfinished runs are named before a question.
const listedRuns = 20

// joinStores has the installed Centurion join each store that names a database
// elsewhere, as after a move, to the database beside it. further are databases
// besides the configured one. What could not be joined is said at the end; the
// install stands either way.
func (in *Installer) joinStores(ctx context.Context, further []string) (closing []string) {
	home := in.path("centurion")
	for _, said := range in.unsearched() {
		closing = append(closing, said+"; run 'lgs update' again once it can be read")
	}
	configured, err := service.Database(home)
	if err != nil {
		return closing
	}
	program := in.path("current", "centurion", "bin", "centurion")
	// A move that copied: a second database is joined and no more.
	moving := in.Import != nil && len(in.Import.Joins()) > 0
	if !rejoin.Offered(ctx, program, home) {
		d := databases{Name: configured}
		// A copied store names the database of the old folder. Before the copy
		// is brought up to date, asking Centurion does not show that.
		if moving && isFile(d.files()[1]) {
			in.unjoined = true
			return append(closing, noDaemon+": the copied store belongs to the database of the old install. "+
				"This release's Centurion cannot join them; runs can still be listed once it is brought up to date")
		}
		if d.present() {
			if line := in.storeElsewhere(ctx, d); line != "" {
				in.unjoined = true
				closing = append(closing, noDaemon+": "+line+". This release's Centurion cannot join them; runs can still be listed")
			}
		}
		return closing
	}
	for _, database := range unique(slices.Concat([]string{configured}, further, in.Found)) {
		if !isFile(database) {
			continue
		}
		r, err := rejoin.Check(ctx, program, home, database)
		if errors.Is(err, rejoin.ErrNotEngine) {
			continue
		}
		if database != configured {
			if left, why := in.notTheMoves(database, r, err); left {
				if why != "" {
					closing = append(closing, why)
				}
				continue
			}
		}
		if err == nil && r.State == rejoin.Elsewhere && r.Refusal == nil {
			var declined bool
			if r, declined, err = in.mayJoin(ctx, program, database, r); declined {
				in.unjoined = in.unjoined || database == configured
				closing = append(closing, database+" is not joined, as its unfinished runs were not kept: "+in.noService(database)+
					". Cancel those that must not go on, with the commands above, then run 'lgs update'; or run 'lgs update' "+
					"at a terminal and answer yes to keep them")
				continue
			}
			// What Centurion refuses, or does not answer, on the second look
			// is said below.
			if err == nil && r.Refusal == nil {
				r, err = rejoin.Join(ctx, program, home, database)
				if err == nil && r.Refusal == nil {
					in.say("joined Centurion's store to %s", database)
					closing = append(closing, in.uncompared(r, database)...)
					if database != configured {
						closing = append(closing, in.onlyJoined(database))
					}
					continue
				}
			}
		} else if err == nil && database != configured && r.Refusal == nil && (moving || in.behind(ctx, database)) {
			closing = append(closing, in.onlyJoined(database))
		}
		if err == nil {
			closing = append(closing, in.uncompared(r, database)...)
		}
		switch {
		case err != nil:
			in.unjoined = in.unjoined || database == configured
			closing = append(closing, "could not ask whether Centurion's store belongs to "+filepath.Clean(database)+": "+err.Error())
		case r.State == rejoin.Elsewhere:
			in.unjoined = in.unjoined || database == configured
			in.saidRefusal = true
			closing = append(closing, in.noService(database)+" until its store is joined to "+database+", and Centurion refuses:\n  "+
				in.why(r, database)+"\nThen run 'lgs update'")
		}
	}
	return closing
}

// joinBeforeBackup has the centurion of the release being installed join the
// configured database's store, while the database is still as the installed one
// left it. What is refused is said here, and in full once the release is in.
func (in *Installer) joinBeforeBackup(ctx context.Context, program string, old manifest.Manifest, m release.Manifest) (closing []string) {
	database, r, ok := in.checkJoin(ctx, program)
	if !ok {
		return nil
	}
	if r.Refusal == nil {
		now, declined, err := in.mayJoin(ctx, program, database, r)
		if declined {
			in.refusedJoin, in.heldJoin = true, true
			if !in.warnedBack && old.Release != "" && in.toolsChange(old, m) {
				in.say("Centurion's store is not joined to %s: going on, lgs will not go back to release %s", database, old.Release)
			}
			return nil
		}
		if r = now; err == nil && r.Refusal == nil {
			joined, err := rejoin.Join(ctx, program, in.path("centurion"), database)
			if err == nil && joined.Refusal == nil {
				in.say("joined Centurion's store to %s", database)
				in.joinedStore = database
				return in.uncompared(joined, database)
			}
			why := ""
			if err != nil {
				why = err.Error()
			} else {
				why = joined.Refusal.Lines()
			}
			in.refusedJoin = true
			in.say("Centurion's store could not be joined to %s, so a backup made now would be of a store that is not joined: %s",
				database, why)
			return nil
		}
		// Refused or not answered after the yes: the store stays as it is.
		if err != nil {
			in.refusedJoin = true
			return nil
		}
	}
	in.refusedJoin = true
	// With no release recorded there is none to go back to.
	if !in.warnedBack && old.Release != "" && in.toolsChange(old, m) {
		in.say("%s", noGoingBack(old, database, r))
	}
	return nil
}

// checkJoin is what the centurion at program says of the configured database,
// where its store belongs to another.
func (in *Installer) checkJoin(ctx context.Context, program string) (database string, r rejoin.Report, ok bool) {
	home := in.path("centurion")
	database, err := service.Database(home)
	if err != nil || !isFile(database) || !rejoin.Offered(ctx, program, home) {
		return "", r, false
	}
	r, err = rejoin.Check(ctx, program, home, database)
	return database, r, err == nil && r.State == rejoin.Elsewhere
}

// mayJoin asks a person before a store with unfinished runs is joined, as a run
// that ended elsewhere would act again: one that no other database holds, as
// one that it does hold is a refusal. A yes keeps the runs that were shown, and
// it is asked again when they are others by then. Without a yes it reports
// declined; else the report to go by, or why Centurion did not answer.
func (in *Installer) mayJoin(ctx context.Context, program, database string, r rejoin.Report) (now rejoin.Report, declined bool, err error) {
	for len(r.Unfinished) > 0 {
		shown := database + runsOf(r)
		yes, asked := in.kept[shown]
		if !asked {
			in.say("%s", in.unproven(database, r))
			yes = in.KeepRuns != nil && in.KeepRuns(ctx)
			if in.kept == nil {
				in.kept = map[string]bool{}
			}
			in.kept[shown] = yes
		}
		if !yes {
			return r, true, nil
		}
		now, err = rejoin.Check(ctx, program, in.path("centurion"), database)
		if err != nil || now.State != rejoin.Elsewhere || now.Refusal != nil || database+runsOf(now) == shown {
			return now, false, err
		}
		r = now
	}
	return r, false, nil
}

// runsOf is which runs the report holds as unfinished.
func runsOf(r rejoin.Report) string {
	var ids []string
	for _, run := range r.Unfinished {
		ids = append(ids, run.ID)
	}
	slices.Sort(ids)
	return "\x00" + strings.Join(ids, "\x00")
}

// unproven names the unfinished runs of a store that is to be joined, why they
// are asked about, and the commands that show and cancel them.
func (in *Installer) unproven(database string, r rejoin.Report) string {
	at := tool.Line(r.Remembered, saidBytes)
	found := "could be compared with no other database: there is no Centurion database at " + at
	if r.Uncompared == 0 {
		found = "cannot be told to be at work here only: the database at " + at + " does not hold them"
	}
	return fmt.Sprintf("%d unfinished run(s) of %s %s. A run that was finished elsewhere would act again here. Until you "+
		"keep them nothing is joined, and %s. Do not use --local on this database until this is settled. The runs:%s",
		len(r.Unfinished), database, found, in.noService(database), in.runCommands(database, r.Unfinished))
}

// runCommands names runs with the commands that show and cancel each, which
// need no joined store.
func (in *Installer) runCommands(database string, runs []rejoin.Run) string {
	var b strings.Builder
	command := quoted(in.path("bin", "centurion")) + " --database " + quoted(database)
	for i, run := range runs {
		principal := ""
		if run.Principal != "" && run.Principal != "local" {
			principal = " --principal " + textual.ShellWord(textual.Line(run.Principal, 80))
		}
		line := "\n    " + command + principal + " --daemon never "
		if i == listedRuns {
			fmt.Fprintf(&b, "\n  and %d more, which %srun list shows", len(runs)-i, strings.TrimPrefix(line, "\n    "))
			break
		}
		name := textual.Line(run.ID, 80)
		id := textual.ShellWord(name)
		fmt.Fprintf(&b, "\n  %s (%s)%srun show %s", name, textual.Line(run.State, 40), line, id)
		if run.State == "waiting_user" {
			fmt.Fprintf(&b, "%sgate list %s", line, id)
		}
		fmt.Fprintf(&b, "%srun cancel %s", line, id)
	}
	if !isExecutable(in.path("bin", "centurion")) {
		b.WriteString("\n  These commands work once this install is done.")
	}
	return b.String()
}

// noGoingBack is what a refused join means for the release installed now.
func noGoingBack(old manifest.Manifest, database string, r rejoin.Report) string {
	return fmt.Sprintf("Centurion's store belongs to another database than %s, and cannot be joined to it now (%s): going on, "+
		"lgs will not go back to release %s",
		database, textual.Line(r.Refusal.Code, 60), old.Release)
}

// why is a refusal as a person reads it. Where it names the old home, lgs words
// it: that home is reached with its own program alone, as the new one would
// bring its database up to date.
func (in *Installer) why(r rejoin.Report, database string) string {
	was := in.oldCommand(r.Remembered)
	keep := ""
	if was != "" {
		keep = " Do not use the new centurion on " + tool.Line(in.MovedFrom, saidBytes) +
			": it would bring the old database up to date, and the old one could not read it again."
	}
	switch {
	case r.Refusal.Code == rejoin.HeldElsewhere:
		said := "a daemon or a run holds " + tool.Line(r.Remembered, saidBytes) + "; wait for the run to end"
		if was != "" {
			said += ", or stop it with the old home's own program:\n    " + was + " serve stop\n "
		}
		return said + keep
	case r.Refusal.Code != rejoin.SharedRuns || len(r.Shared) == 0:
		return r.Refusal.Lines()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "a run unfinished here is also in %s, so it could be worked on in both:", tool.Line(r.Remembered, saidBytes))
	for _, s := range r.Shared {
		fmt.Fprintf(&b, "\n    %s %s@%d (principal %s): %s here, %s there", textual.Line(s.ID, 80), textual.Line(s.Workflow, 80),
			s.Version, textual.Line(s.Principal, 80), textual.Line(s.Here, 40), textual.Line(s.There, 40))
	}
	b.WriteString("\n  Cancel each here, which is the one step:")
	for _, s := range r.Shared {
		fmt.Fprintf(&b, "\n    %s --database %s --principal %s --daemon never run cancel %s",
			textual.ShellWord(in.path("bin", "centurion")), textual.ShellWord(database),
			textual.ShellWord(textual.Line(s.Principal, 80)), textual.ShellWord(textual.Line(s.ID, 80)))
	}
	b.WriteString("\n  Such a run cannot go on here after a move: start it anew here")
	if was != "" {
		b.WriteString(", or finish it in the old home with that home's own program:")
		for _, s := range r.Shared {
			// A run that waits for a person is answered at its gate.
			show := "run list"
			if s.There == "waiting_user" {
				show = "gate list " + textual.ShellWord(textual.Line(s.ID, 80))
			}
			line := "\n    " + was + " --principal " + textual.ShellWord(textual.Line(s.Principal, 80)) + " " + show
			if !strings.Contains(b.String()+"\n", line+"\n") {
				b.WriteString(line)
			}
		}
		// gate approve refuses a principal that is no person.
		if slices.ContainsFunc(r.Shared, func(s rejoin.Shared) bool { return s.Principal != "local" && s.There == "waiting_user" }) {
			b.WriteString("\n  For a principal other than local no command to answer a gate is printed: Centurion answers one only " +
				"for a principal that it maps to a person, which lgs cannot tell")
		}
		b.WriteString("\n ")
	} else {
		b.WriteString(".")
	}
	return b.String() + keep
}

// oldCommand is the old home's own centurion on its database remembered, as a
// person runs it, or "" where that home or a program in it is not known.
func (in *Installer) oldCommand(remembered string) string {
	if in.MovedFrom == "" || !within(remembered, in.MovedFrom) {
		return ""
	}
	for _, rel := range []string{"bin/centurion", "current/centurion/bin/centurion"} {
		if program := filepath.Join(in.MovedFrom, rel); isExecutable(program) {
			return "env CENTURION_HOME=" + textual.ShellWord(in.MovedFrom) + " " + textual.ShellWord(program) +
				" --database " + textual.ShellWord(remembered)
		}
	}
	return ""
}

// resolvedPath is path with its links followed, also where the file itself, or
// folders above it, are gone.
func resolvedPath(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	if up := filepath.Dir(path); up != path {
		return filepath.Join(resolvedPath(up), filepath.Base(path))
	}
	return path
}

// within says whether path is under dir, also through links.
func within(path, dir string) bool {
	rel, err := filepath.Rel(resolvedPath(dir), resolvedPath(path))
	return err == nil && filepath.IsLocal(rel)
}

// notTheMoves says of a database that was only found whether it is left alone,
// and the line that says so: one the move brought names its own place in the
// old home, until it is joined and names this one. Any other is a person's copy
// or nothing of lgs's. A store that names nothing is not worth a line.
func (in *Installer) notTheMoves(database string, r rejoin.Report, err error) (left bool, why string) {
	if !slices.Contains(in.Found, database) {
		return false, ""
	}
	if err != nil {
		return true, "left alone: " + database + ", as Centurion could not be asked about it: " + tool.Line(err.Error(), saidBytes)
	}
	if r.State == rejoin.Belongs {
		return false, ""
	}
	if r.State != rejoin.Elsewhere || r.Remembered == "" {
		return true, ""
	}
	rel, err := filepath.Rel(in.path("centurion"), database)
	if err == nil && in.MovedFrom != "" && resolvedPath(r.Remembered) == resolvedPath(filepath.Join(in.MovedFrom, rel)) {
		return false, ""
	}
	return true, "left alone: " + database + ", as its store names the database " + tool.Line(r.Remembered, saidBytes)
}

// noService says that no daemon starts, of the setup or of one further
// database.
func (in *Installer) noService(database string) string {
	if configured, err := service.Database(in.path("centurion")); err == nil && database != configured {
		return "no Centurion background service starts for " + database
	}
	return noDaemon
}

// unsearched is what is said of what could not be read in the search for
// further databases: a folder, or the record of the move.
func (in *Installer) unsearched() (said []string) {
	const unseen = ", so a further Centurion database would not be seen"
	if in.Unrecorded != nil {
		said = append(said, "could not read the record of the move ("+tool.Line(in.Unrecorded.Error(), saidBytes)+")"+unseen)
	}
	for _, folder := range in.Unread {
		said = append(said, "could not read "+tool.Line(folder, saidBytes)+unseen)
	}
	return said
}

// behind says whether the installed Centurion has migrations to apply to a
// second database, which no update applies.
func (in *Installer) behind(ctx context.Context, database string) bool {
	return unapplied(in.installedCenturion(ctx, databases{Name: database}, "--json", "db", "status"))
}

// onlyJoined says of a second database that nothing more was done to it, and
// what brings it up to date.
func (in *Installer) onlyJoined(database string) string {
	command := quoted(in.path("bin", "centurion")) + " --database " + quoted(database) + " --daemon never db "
	return database + " is not backed up or brought up to date, so its runs may not be listed yet. To do that: " +
		command + "backup && " + command + "migrate\n  An older Centurion cannot open a database that a newer one has brought " +
		"up to date: before going back to an earlier release, put that backup back with this one."
}

// uncompared warns of open runs that Centurion could compare with no other
// database. Where the store names one, a person has kept them; where there is
// no store, or one that names none, there is no join to hold, and the commands
// that cancel them are printed.
func (in *Installer) uncompared(r rejoin.Report, database string) []string {
	switch {
	case r.Uncompared == 0:
		return nil
	case r.Remembered != "":
		return []string{fmt.Sprintf("%d unfinished run(s) of %s could not be compared with anything at %s: no other copy of this "+
			"home may go on with them", r.Uncompared, database, tool.Line(r.Remembered, saidBytes))}
	}
	return []string{fmt.Sprintf("%d unfinished run(s) of %s could not be compared with any other database, and one that was "+
		"finished elsewhere would act again here. Do not let another copy of this home go on with them, and cancel those "+
		"that must not go on before Centurion's background service next starts. To see them, and to cancel:%s",
		r.Uncompared, database, in.runCommands(database, r.Unfinished))}
}

// joinProblem is what check says of the configured database's store, and
// whether another 'lgs install' leaves it so.
func (in *Installer) joinProblem(r rejoin.Report, database string) (problems []string, kept int) {
	if r.State != rejoin.Elsewhere {
		return nil, 0
	}
	cannot := "Centurion's daemon cannot start"
	if configured, err := service.Database(in.path("centurion")); err == nil && database != configured {
		cannot = in.noService(database)
	}
	said := cannot + ": the store belongs to the database " + r.Remembered + ", not " + database + ". Runs can still be listed. "
	if r.Refusal == nil && len(r.Unfinished) > 0 {
		return []string{said + fmt.Sprintf("%d unfinished run(s) may have ended elsewhere: 'lgs update' at a terminal shows "+
			"them and asks whether to keep them before it joins", len(r.Unfinished))}, 1
	}
	if r.Refusal == nil {
		return []string{said + "Run 'lgs update' to join them"}, 0
	}
	return []string{said + "'lgs install' does not mend this, as Centurion refuses to join them:\n  " + in.why(r, database)}, 1
}

// unique is paths without repeats, in their order.
func unique(paths []string) []string {
	var out []string
	for _, p := range paths {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}
