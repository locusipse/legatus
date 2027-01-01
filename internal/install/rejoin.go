package install

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/locusipse/legatus/internal/rejoin"
	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/tool"
)

const noDaemon = "Centurion's background service cannot start"

// joinStores has the installed Centurion join each store that names a database
// elsewhere, as after a move, to the database beside it. further are databases
// besides the configured one. What could not be joined is said at the end; the
// install stands either way.
func (in *Installer) joinStores(ctx context.Context, further []string) (closing []string) {
	home := in.path("centurion")
	configured, err := service.Database(home)
	if err != nil {
		return nil
	}
	program := in.path("current", "centurion", "bin", "centurion")
	if !rejoin.Offered(ctx, program, home) {
		d := databases{Name: configured}
		if d.present() {
			if line := in.storeElsewhere(ctx, d); line != "" {
				closing = append(closing, noDaemon+": "+line+". This release's Centurion cannot join them; runs can still be listed")
			}
		}
		return closing
	}
	for _, database := range unique(append([]string{configured}, further...)) {
		if !isFile(database) {
			continue
		}
		r, err := rejoin.Check(ctx, program, home, database)
		if errors.Is(err, rejoin.ErrNotEngine) {
			continue
		}
		if err == nil && r.State == rejoin.Elsewhere && r.Refusal == nil {
			if r, err = rejoin.Join(ctx, program, home, database); err == nil && r.Refusal == nil {
				in.say("joined Centurion's store to %s", database)
				closing = append(closing, uncompared(r, database)...)
				continue
			}
		}
		if err == nil {
			closing = append(closing, uncompared(r, database)...)
		}
		switch {
		case err != nil:
			closing = append(closing, "could not ask whether Centurion's store belongs to "+filepath.Clean(database)+": "+err.Error())
		case r.State == rejoin.Elsewhere:
			closing = append(closing, noDaemon+" until its store is joined to "+database+", and Centurion refuses:\n  "+
				r.Refusal.Lines()+"\nThen run 'lgs update'")
		}
	}
	return closing
}

// uncompared warns of open runs that Centurion could compare with no other
// database, so that a copy of this home elsewhere is not seen.
func uncompared(r rejoin.Report, database string) []string {
	if r.Uncompared == 0 {
		return nil
	}
	with := "any other database"
	if r.Remembered != "" {
		with = "anything at " + tool.Line(r.Remembered, saidBytes)
	}
	return []string{fmt.Sprintf("%d unfinished run(s) of %s could not be compared with %s: no other copy of this home may go on with them",
		r.Uncompared, database, with)}
}

// joinProblem is what check says of the configured database's store, and
// whether another 'lgs install' leaves it so.
func joinProblem(r rejoin.Report, database string) (problems []string, kept int) {
	if r.State != rejoin.Elsewhere {
		return nil, 0
	}
	said := "Centurion's daemon cannot start: the store belongs to the database " + r.Remembered + ", not " + database +
		". Runs can still be listed. "
	if r.Refusal == nil {
		return []string{said + "Run 'lgs update' to join them"}, 0
	}
	return []string{said + "'lgs install' does not mend this, as Centurion refuses to join them:\n  " + r.Refusal.Lines()}, 1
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
