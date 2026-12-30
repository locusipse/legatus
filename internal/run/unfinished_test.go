package run

import (
	"path/filepath"
	"testing"
)

// What is stopping a daemon asks: every run that has not ended, whoever's
// workflow it is, and never an answer that could read as none when the daemon
// cannot say.
func TestUnfinishedAsksTheDaemon(t *testing.T) {
	f := newFixture(t)
	db := filepath.Join(f.root, "c/data/centurion.db")
	if runs, err := Unfinished(t.Context(), db); err != nil || runs == nil || len(runs) != 0 {
		t.Fatal(runs, err)
	}
	f.begin(work)
	runs, err := Unfinished(t.Context(), db)
	if err != nil || len(runs) != 1 || runs[0].ID != "run-1" || runs[0].Status == "" {
		t.Fatal(runs, err)
	}
	f.d.Without("run.list")
	if runs, err := Unfinished(t.Context(), db); err == nil {
		t.Fatal(runs)
	}
}
