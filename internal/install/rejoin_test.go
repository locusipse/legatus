package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A store that belongs to a database elsewhere, as in a setup moved before
// Centurion could join them, is joined by the next install or update.
func TestAnInstallJoinsAStoreThatBelongsElsewhere(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "1")
	f := newFixture(t)
	dir := releaseDir(t, "1", full("1"))
	f.install(t, "1", full("1"))
	db := f.path("centurion/data/centurion.db")
	const old = "/old/data/centurion.db"
	write(t, db, "a database")
	write(t, db+".remembered", old+"\n")
	again := func() string {
		t.Helper()
		*f.said = nil
		res, err := f.installer(dir).Install(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(append(*f.said, res.Closing...), "\n")
	}

	r, _ := f.check(t, dir)
	if len(r.Problems) != 1 || !strings.Contains(r.Problems[0], old) || !strings.Contains(r.Problems[0], "'lgs update'") {
		t.Fatal(r.Problems)
	}
	if said := again(); !strings.Contains(said, "joined Centurion's store") {
		t.Error(said)
	}
	if got := strings.TrimSpace(read(t, db+".remembered")); got != db {
		t.Fatalf("the store belongs to %s", got)
	}
	if r, _ := f.check(t, dir); len(r.Problems) != 0 {
		t.Fatal(r.Problems)
	}

	// Refused, the update still ends well and says what stands in the way.
	write(t, db+".remembered", old+"\n")
	write(t, db+".refuse", "shared_runs\n")
	said := again()
	for _, want := range []string{"background service cannot start", "the fake refuses: shared_runs"} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in:\n%s", want, said)
		}
	}
	if got := strings.TrimSpace(read(t, db+".remembered")); got != old {
		t.Fatalf("the store belongs to %s", got)
	}
	r, _ = f.check(t, dir)
	if len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "the fake refuses: shared_runs") ||
		strings.Contains(r.Broken().Error(), "writes it again") {
		t.Fatal(r.Problems, r.Broken())
	}
	if err := os.Remove(db + ".refuse"); err != nil {
		t.Fatal(err)
	}
}

// A release whose Centurion cannot join them says so.
func TestAnInstallOfAnOlderCenturionSaysItCannotJoinTheStore(t *testing.T) {
	const warning = "warning: the store belongs to the engine database /old/centurion.db, not /new/centurion.db"
	f := newFixture(t)
	c := full("1")
	c["centurion"]["bin/centurion"] = strings.Replace(c["centurion"]["bin/centurion"], "#!/bin/sh\n", `#!/bin/sh
case "$*" in
"--daemon never gate list "*) echo '`+warning+`' >&2; exit 1 ;;
esac
`, 1)
	f.install(t, "1", c)
	write(t, f.path("centurion/data/centurion-store.db"), "a store")
	res, err := f.installer(releaseDir(t, "1", c)).Install(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	said := strings.Join(res.Closing, "\n")
	for _, want := range []string{"background service cannot start", "not /new/centurion.db", "cannot join"} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in:\n%s", want, said)
		}
	}
}

// Where nothing is at the old place, unfinished runs cannot be compared with
// it, and the person is told.
func TestAnInstallSaysWhenUnfinishedRunsCouldNotBeCompared(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "1")
	f := newFixture(t)
	f.install(t, "1", full("1"))
	db := f.path("centurion/data/centurion.db")
	write(t, db, "a database")
	write(t, db+".remembered", "/old/data/centurion.db\n")
	write(t, db+".unfinished", `[{"id":"run-a","state":"waiting_user","principal":"local"}]`)
	in := f.installer(releaseDir(t, "1", full("1")))
	in.KeepRuns = func(context.Context) bool { return true }
	res, err := in.Install(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	said := strings.Join(res.Closing, "\n")
	for _, want := range []string{"could not be compared with anything at /old/data/centurion.db", "1 unfinished run"} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in:\n%s", want, said)
		}
	}
}

// A copy whose store lay elsewhere has none to join, and its open runs may
// still go on in the other home.
func TestAnInstallPassesOnTheWarningWithoutAStore(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "1")
	f := newFixture(t)
	f.install(t, "1", full("1"))
	db := f.path("centurion/data/centurion.db")
	write(t, db, "a database")
	write(t, db+".nostore", "")
	write(t, db+".unfinished", `[{"id":"run-a","state":"waiting_user","principal":"local"}]`)
	res, err := f.installer(releaseDir(t, "1", full("1"))).Install(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	said := strings.Join(res.Closing, "\n")
	for _, want := range []string{"1 unfinished run(s)", "would act again", "--daemon never run show run-a", "Do not let another copy",
		"before Centurion's background service next starts", "--daemon never run cancel run-a"} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in:\n%s", want, said)
		}
	}
}

// An update joins a moved store before it backs the database up: a backup of a
// store that belongs elsewhere does not say which Centurion used it, and going
// back could not use it.
func TestAnUpdateJoinsTheStoreBeforeItBacksUp(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "2")
	f := newFixture(t)
	f.install(t, "1", full("1"))
	db := f.path("centurion/data/centurion.db")
	write(t, db, "a database")
	write(t, db+".remembered", "/old/data/centurion.db\n")
	*f.said = nil
	res, err := f.installer(releaseDir(t, "2", full("2"))).Install(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	order := read(t, f.path("centurion/order"))
	if !strings.HasPrefix(order, "rejoin "+db+"\nbackup\n") {
		t.Fatalf("%q", order)
	}
	said := strings.Join(append(*f.said, res.Closing...), "\n")
	if strings.Count(said, "joined Centurion's store") != 1 || strings.Contains(said, "going back") {
		t.Fatal(said)
	}
}

// Refused, the update goes on, and says before it does that it cannot be gone
// back from.
func TestAnUpdateSaysThatARefusedJoinRulesOutGoingBack(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "2")
	f := newFixture(t)
	f.install(t, "1", full("1"))
	db := f.path("centurion/data/centurion.db")
	write(t, db, "a database")
	write(t, db+".remembered", "/old/data/centurion.db\n")
	write(t, db+".refuse", "shared_runs\n")
	*f.said = nil
	if _, err := f.installer(releaseDir(t, "2", full("2"))).Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	said := strings.Join(*f.said, "\n")
	warned := strings.Index(said, "lgs will not go back to release 1")
	if backed := strings.Index(said, "backed up"); warned < 0 || backed < warned {
		t.Fatal(said)
	}
}

// For a run that is open in both homes there is one step, in the new one; the
// old home is reached with its own program alone.
func TestTheWayOutNamesTheOldHomesOwnProgram(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "1")
	f := newFixture(t)
	f.install(t, "1", full("1"))
	db := f.path("centurion/data/centurion.db")
	old := filepath.Join(t.TempDir(), ".centurion")
	remembered := filepath.Join(old, "data", "centurion.db")
	write(t, db, "a database")
	write(t, db+".remembered", remembered+"\n")
	write(t, db+".refuse", "shared_runs\n")
	write(t, db+".shared", `[{"id":"run-a","workflow":"build","version":2,"principal":"alice","here":"waiting_user","there":"pending"},`+
		`{"id":"run-c","workflow":"build","version":2,"principal":"alice","here":"pending","there":"pending"},`+
		`{"id":"run-b","workflow":"build","version":2,"principal":"local","here":"pending","there":"waiting_user"}]`)
	said := func() string {
		t.Helper()
		in := f.installer(releaseDir(t, "1", full("1")))
		in.MovedFrom = old
		res, err := in.Install(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(res.Closing, "\n")
	}
	here := f.path("bin/centurion") + " --database " + db + " --principal alice --daemon never run cancel run-a"

	// With no old program, only the cancel in the new home is printed.
	got := said()
	if !strings.Contains(got, here) || !strings.Contains(got, "build@2") || strings.Contains(got, old+"/bin") ||
		strings.Contains(got, "the fake refuses") {
		t.Fatal(got)
	}

	write(t, old+"/bin/centurion", "#!/bin/sh\n")
	if err := os.Chmod(old+"/bin/centurion", 0o755); err != nil {
		t.Fatal(err)
	}
	got = said()
	for _, want := range []string{here, "env CENTURION_HOME=" + old + " " + old + "/bin/centurion --database " + remembered,
		"Do not use the new centurion on " + old,
		remembered + " --principal alice run list\n", remembered + " --principal local gate list run-b\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}

	if n := strings.Count(got, "--principal alice run list"); n != 1 {
		t.Errorf("%d times:\n%s", n, got)
	}

	write(t, db+".refuse", "old_in_use\n")
	got = said()
	if !strings.Contains(got, old+"/bin/centurion --database "+remembered+" serve stop") || strings.Contains(got, "the fake refuses") {
		t.Fatal(got)
	}
}

// An install over data that an uninstall kept backs it up too, so a moved
// store is joined first there as well.
func TestAnInstallOverKeptDataJoinsTheStoreBeforeItBacksUp(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "2")
	f := newFixture(t)
	f.install(t, "1", full("1"))
	db := f.path("centurion/data/centurion.db")
	write(t, db, "a database")
	write(t, db+".remembered", "/old/data/centurion.db\n")
	if err := f.installer("").Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.install(t, "2", full("2"))
	if order := read(t, f.path("centurion/order")); !strings.HasPrefix(order, "rejoin "+db+"\nbackup\n") {
		t.Fatalf("%q", order)
	}
}

// A backup that fails after the join leaves the store joined, and that is
// said.
func TestABackupThatFailsAfterTheJoinSaysTheStoreWasJoined(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "2")
	f := newFixture(t)
	f.install(t, "1", full("1"))
	db := f.path("centurion/data/centurion.db")
	write(t, db, "a database")
	write(t, db+".remembered", "/old/data/centurion.db\n")
	t.Setenv("FAKE_DB_FAIL", "backup")
	err := f.to(t, "2", full("2"))
	if err == nil || !strings.Contains(err.Error(), "store was joined to "+db) ||
		!strings.Contains(err.Error(), "nothing else was changed") {
		t.Fatal(err)
	}
}

// A backup made while the store could not be joined is not offered for going
// back: where it lies is said, and no command that restores it.
func TestARefusedJoinSaysThatGoingBackIsOver(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "2")
	f := newFixture(t)
	f.install(t, "1", full("1"))
	db := f.path("centurion/data/centurion.db")
	write(t, db, "a database")
	write(t, db+".remembered", "/old/data/centurion.db\n")
	write(t, db+".refuse", "shared_runs\n")
	res, err := f.installer(releaseDir(t, "2", full("2"))).Install(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	said := strings.Join(res.Closing, "\n")
	for _, want := range []string{"lgs cannot go back to release 1", f.path("centurion/data/backups/1"), "settle the two homes"} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in:\n%s", want, said)
		}
	}
	if strings.Contains(said, "db restore") || strings.Contains(said, "--yes") {
		t.Fatal(said)
	}
}

// A run that was cut off installs the same release again: the store is still
// joined before the backup.
func TestTheSameReleaseAgainJoinsTheStoreBeforeItBacksUp(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "2")
	f := newFixture(t)
	f.install(t, "2", full("2"))
	db := f.path("centurion/data/centurion.db")
	write(t, db, "a database")
	write(t, db+".remembered", "/old/data/centurion.db\n")
	if err := os.Remove(f.path("centurion/order")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	f.install(t, "2", full("2"))
	if order := read(t, f.path("centurion/order")); !strings.HasPrefix(order, "rejoin "+db+"\nbackup\n") {
		t.Fatalf("%q", order)
	}

	// Refused, trying again backs the unchanged database up no further.
	write(t, db+".remembered", "/old/data/centurion.db\n")
	write(t, db+".refuse", "shared_runs\n")
	write(t, db+".used", "unknown\n")
	if err := os.Remove(f.path("centurion/order")); err != nil {
		t.Fatal(err)
	}
	*f.said = nil
	f.install(t, "2", full("2"))
	order, _ := os.ReadFile(f.path("centurion/order"))
	if said := strings.Join(*f.said, "\n"); strings.Contains(string(order), "backup") || strings.Contains(said, "will not go back") {
		t.Fatalf("%q\n%s", order, said)
	}
}

// While the store is not joined the daemon cannot start, so waiting runs are
// not said to go on with it.
func TestWaitingRunsAreNotSaidToGoOnWhileTheStoreIsNotJoined(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "2")
	f := newFixture(t)
	f.install(t, "1", full("1"))
	db := f.path("centurion/data/centurion.db")
	write(t, db, "a database")
	write(t, db+".remembered", "/old/data/centurion.db\n")
	write(t, db+".refuse", "shared_runs\n")
	write(t, f.path("centurion/runs.txt"), "R-1  wait  waiting\n")
	*f.said = nil
	said := f.closing(t, "2")
	if !strings.Contains(said, "R-1 wait waiting") || !strings.Contains(said, "lgs started none of them") {
		t.Fatal(said)
	}
	if strings.Contains(said, "next starts") || !strings.Contains(said, "none of them goes on until the store is joined") {
		t.Error(said)
	}
}

// unproven is a setup of release 1 whose store names a database that is gone,
// with an unfinished run.
func unproven(t *testing.T) (f fixture, db string) {
	t.Helper()
	t.Setenv("FAKE_REJOIN", "1 2")
	f = newFixture(t)
	f.install(t, "1", full("1"))
	db = f.path("centurion/data/centurion.db")
	write(t, db, "a database")
	write(t, db+".remembered", "/old/data/centurion.db\n")
	write(t, db+".unfinished", `[{"id":"run-a","state":"waiting_user","principal":"local"}]`)
	*f.said = nil
	return f, db
}

// updated updates to release 2 and returns everything said.
func (f fixture) updated(t *testing.T, set func(*Installer)) string {
	t.Helper()
	*f.said = nil
	in := f.installer(releaseDir(t, "2", full("2")))
	set(in)
	res, err := in.Install(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(append(*f.said, res.Closing...), "\n")
}

func (f fixture) joins(t *testing.T) int {
	t.Helper()
	order, _ := os.ReadFile(f.path("centurion/order"))
	return strings.Count(string(order), "rejoin ")
}

// Runs that can be compared with nothing are kept only on a yes. Without one
// nothing is joined, and the update goes on.
func TestRunsThatNothingComparesWithAreNotJoinedWithoutAYes(t *testing.T) {
	for name, set := range map[string]func(*Installer){
		"no terminal": func(*Installer) {},
		"no":          func(in *Installer) { in.KeepRuns = func(context.Context) bool { return false } },
		"go on":       func(in *Installer) { in.GoOn, in.Ask = true, func(context.Context, string) bool { return true } },
	} {
		t.Run(name, func(t *testing.T) {
			f, db := unproven(t)
			said := f.updated(t, set)
			if n := f.joins(t); n != 0 {
				t.Fatal("joined:\n" + said)
			}
			run := f.path("bin/centurion") + "' --database '" + db + "' --daemon never "
			for _, want := range []string{"1 unfinished run(s)", "would act again", run + "run show run-a", run + "gate list run-a",
				run + "run cancel run-a", "'lgs update'", "lgs will not go back to release 1", "lgs: 1 -> 2"} {
				if !strings.Contains(said, want) {
					t.Errorf("no %q in:\n%s", want, said)
				}
			}
			if strings.Contains(said, "settle the two homes") {
				t.Error(said)
			}
			dir := releaseDir(t, "2", full("2"))
			r, _ := f.check(t, dir)
			if len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "asks whether to keep them") ||
				strings.Contains(r.Broken().Error(), "writes it again") {
				t.Fatal(r.Problems)
			}
		})
	}
}

// A yes joins, and is asked once, after the runs were shown.
func TestAYesKeepsTheRunsThatWereShown(t *testing.T) {
	f, _ := unproven(t)
	asked := 0
	said := f.updated(t, func(in *Installer) {
		in.KeepRuns = func(context.Context) bool {
			asked++
			if !strings.Contains(strings.Join(*f.said, "\n"), "run cancel run-a") || f.joins(t) != 0 {
				t.Error("asked before the runs were shown, or joined before asking")
			}
			return true
		}
	})
	if asked != 1 || f.joins(t) != 1 {
		t.Fatalf("asked %d times, joined %d times:\n%s", asked, f.joins(t), said)
	}
}

// A yes holds for the runs shown: with another one it is asked again.
func TestRunsThatChangeAfterAYesAreAskedAbout(t *testing.T) {
	f, db := unproven(t)
	asked := 0
	said := f.updated(t, func(in *Installer) {
		in.KeepRuns = func(context.Context) bool {
			asked++
			if asked > 1 {
				return false
			}
			write(t, db+".unfinished", `[{"id":"run-a","state":"waiting_user","principal":"local"},{"id":"run-b","state":"pending","principal":"alice"}]`)
			return true
		}
	})
	if asked != 2 || f.joins(t) != 0 || !strings.Contains(said, "--principal alice --daemon never run cancel run-b") {
		t.Fatalf("asked %d times, joined %d times:\n%s", asked, f.joins(t), said)
	}
}

// Nothing is asked where nothing is left unfinished, or where the other
// database holds a run, which is a refusal.
func TestNothingIsAskedWithoutUnfinishedRunsOrWithARefusal(t *testing.T) {
	for name, set := range map[string]func(db string){
		"none unfinished": func(db string) { _ = os.Remove(db + ".unfinished") },
		"refused":         func(db string) { write(t, db+".refuse", "shared_runs\n") },
	} {
		t.Run(name, func(t *testing.T) {
			f, db := unproven(t)
			set(db)
			f.updated(t, func(in *Installer) {
				in.KeepRuns = func(context.Context) bool { t.Error("asked"); return false }
			})
		})
	}
}

// Another database at the old path says nothing of a run that it does not
// hold.
func TestAnotherDatabaseAtTheOldPathIsAskedAboutToo(t *testing.T) {
	f, db := unproven(t)
	other := filepath.Join(t.TempDir(), "centurion.db")
	write(t, other, "a database")
	write(t, db+".remembered", other+"\n")
	said := f.updated(t, func(*Installer) {})
	if f.joins(t) != 0 || !strings.Contains(said, "the database at "+other+" does not hold them") ||
		!strings.Contains(said, "Do not use --local on this database until this is settled.") || strings.Contains(said, "refuses that") || !strings.Contains(said, "run cancel run-a") {
		t.Fatal(said)
	}
	r, _ := f.check(t, releaseDir(t, "2", full("2")))
	if len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "asks whether to keep them") {
		t.Fatal(r.Problems)
	}
}

// Where Centurion refuses, or cannot be asked, after a yes, that is what is
// said.
func TestAFailureAfterAYesIsNotCalledANo(t *testing.T) {
	for file, want := range map[string]string{".refuse": "Centurion refuses", ".fails": "could not ask whether"} {
		t.Run(file, func(t *testing.T) {
			f, db := unproven(t)
			said := f.updated(t, func(in *Installer) {
				in.KeepRuns = func(context.Context) bool { write(t, db+file, "busy\n"); return true }
			})
			if f.joins(t) != 0 || !strings.Contains(said, want) || strings.Contains(said, "were not kept") {
				t.Fatal(said)
			}
		})
	}
}

// A join that fails after a yes leaves the backup one of a store that is not
// joined, which is said before it is made.
func TestAJoinThatFailsAfterAYesIsSaid(t *testing.T) {
	f, db := unproven(t)
	yes := func(in *Installer) {
		in.KeepRuns = func(context.Context) bool { write(t, db+".nojoin", ""); return true }
	}
	said := f.updated(t, yes)
	const line = "so a backup made now would be of a store that is not joined"
	warned, backed := strings.Index(said, line), strings.Index(said, "backed up")
	if warned < 0 || backed < warned || !strings.Contains(said, "the fake cannot join") || strings.Contains(said, "as printed above") {
		t.Fatal(said)
	}
	// The same release again backs nothing up, and the line stays true.
	said = f.updated(t, yes)
	// The fake's database is no SQLite file, so the backups are only counted.
	got, err := filepath.Glob(f.path("centurion/data/backups/*/" + backedUpKind))
	if err != nil || len(got) != 1 || !strings.Contains(said, line) ||
		strings.Contains(said, "the backup made now") {
		t.Fatalf("%v %q:\n%s", err, got, said)
	}
}

// The end speaks of steps above only where some were printed.
func TestTheEndNamesNoStepsThatWereNotPrinted(t *testing.T) {
	f, db := unproven(t)
	said := f.updated(t, func(in *Installer) {
		in.KeepRuns = func(context.Context) bool { write(t, db+".fails", ""); return true }
	})
	if !strings.Contains(said, "cannot go back to release 1") || strings.Contains(said, "above") {
		t.Fatal(said)
	}
}

// A second database of a moved home follows the same rule.
func TestASecondDatabaseIsJoinedOnlyWithAYesToo(t *testing.T) {
	f, db := unproven(t)
	if err := os.Remove(db + ".unfinished"); err != nil {
		t.Fatal(err)
	}
	second := f.path("centurion/data/second.db")
	write(t, second, "a database")
	write(t, second+".remembered", "/old/data/second.db\n")
	write(t, second+".unfinished", `[{"id":"run-s","state":"waiting_user","principal":"local"}]`)
	asked := 0
	said := f.updated(t, func(in *Installer) {
		in.Moved = []string{second}
		in.KeepRuns = func(context.Context) bool { asked++; return false }
	})
	order := read(t, f.path("centurion/order"))
	if asked != 1 || strings.Contains(order, "rejoin "+second) || !strings.Contains(order, "rejoin "+db) ||
		!strings.Contains(said, second+"' --daemon never run cancel run-s") {
		t.Fatalf("asked %d times, %q:\n%s", asked, order, said)
	}
}

// A second database of a moved home is joined by an update without a question
// where nothing of it is unfinished, and check is not sound until then.
func TestAnUpdateJoinsASecondDatabaseAndCheckNamesItUntilThen(t *testing.T) {
	f, db := unproven(t)
	if err := os.Remove(db + ".unfinished"); err != nil {
		t.Fatal(err)
	}
	write(t, db+".remembered", db+"\n")
	second := f.path("centurion/data/second.db")
	write(t, second, "a database")
	write(t, second+".remembered", "/old/data/second.db\n")
	in := f.installer(releaseDir(t, "1", full("1")))
	in.Moved = []string{second}
	r, err := in.Check(t.Context())
	if err != nil || len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "not "+second) ||
		!strings.Contains(r.Problems[0], "'lgs update'") {
		t.Fatal(err, r.Problems)
	}
	said := f.updated(t, func(in *Installer) {
		in.Moved = []string{second}
		in.KeepRuns = func(context.Context) bool { t.Error("asked"); return false }
	})
	if !strings.Contains(read(t, f.path("centurion/order")), "rejoin "+second+"\n") ||
		!strings.Contains(said, second+"' --daemon never db backup && ") {
		t.Fatal(said)
	}
}

// One that is joined and behind the release's Centurion is left for the person,
// with the command, at every update.
func TestAnUpdateSaysHowToBringASecondDatabaseUpToDate(t *testing.T) {
	f, db := unproven(t)
	write(t, db+".remembered", db+"\n")
	second := f.path("centurion/data/second.db")
	write(t, second, "a database")
	write(t, second+".remembered", second+"\n")
	release := releaseDir(t, "2", full("2"))
	updated := func() string {
		t.Helper()
		*f.said = nil
		in := f.installer(release)
		in.Moved = []string{second}
		res, err := in.Install(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(append(*f.said, res.Closing...), "\n")
	}
	if said := updated(); strings.Contains(said, second) {
		t.Fatal("up to date:", said)
	}
	write(t, second+".unapplied", "")
	if said := updated(); !strings.Contains(said, second+"' --daemon never db backup && ") {
		t.Fatal(said)
	}
}

// movedHome is a home a move from /old filled, joined, with a database found in
// its Centurion folder, which is returned.
func movedHome(t *testing.T, rel string) (f fixture, database string, release string) {
	t.Helper()
	f, db := unproven(t)
	if err := os.Remove(db + ".unfinished"); err != nil {
		t.Fatal(err)
	}
	write(t, db+".remembered", db+"\n")
	database = f.path("centurion/" + rel)
	write(t, database, "a database")
	return f, database, releaseDir(t, "2", full("2"))
}

// updatedFound updates with the found databases and returns everything said,
// and what check then finds.
func (f fixture) updatedFound(t *testing.T, release string, found ...string) (said, checked string, problems []string) {
	t.Helper()
	*f.said = nil
	in := f.installer(release)
	in.Found, in.MovedFrom = found, "/old"
	res, err := in.Install(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	said = strings.Join(append(*f.said, res.Closing...), "\n")
	*f.said = nil
	r, err := in.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return said, strings.Join(*f.said, "\n"), r.Problems
}

// A found database is the move's only where its store names its own place in
// the old home. Anything else is left alone, with one line that says so.
func TestAFoundStoreThatIsNotTheMovesIsLeftAlone(t *testing.T) {
	const unasked, named = ", as Centurion could not be asked about it: ", ", as its store names the database "
	for name, is := range map[string]struct {
		files map[string]string
		why   string
	}{
		"a copy made before it was joined": {map[string]string{".remembered": "/old/data/second.db\n"}, named + "/old/data/second.db"},
		"a copy made after it was joined":  {map[string]string{".remembered": "HOME/centurion/data/second.db\n"}, named + "HOME/centurion/data/second.db"},
		"another home's":                   {map[string]string{".remembered": "/another/data-mine/second.db\n"}, named},
		"a store that names nothing":       {},
		"one that cannot be asked about":   {map[string]string{".fails": ""}, unasked},
		"one that is refused":              {map[string]string{".remembered": "/old/data/second.db\n", ".refuse": "shared_runs\n"}, named},
	} {
		t.Run(name, func(t *testing.T) {
			f, database, release := movedHome(t, "data-mine/second.db")
			for end, content := range is.files {
				write(t, database+end, strings.ReplaceAll(content, "HOME", f.home))
			}
			write(t, database+".unfinished", `[{"id":"run-m","state":"waiting_user","principal":"local"}]`)
			said, checked, problems := f.updatedFound(t, release, database)
			if strings.Contains(read(t, f.path("centurion/order")), "rejoin "+database) || len(problems) != 0 {
				t.Fatalf("%q:\n%s", problems, said)
			}
			for _, out := range []string{said, checked} {
				want := 0
				if is.why != "" {
					want = 1
				}
				line := "left alone: " + database + strings.ReplaceAll(is.why, "HOME", f.home)
				if strings.Count(out, database) < want || strings.Count(out, "left alone: ") != want ||
					want == 1 && !strings.Contains(out, line) || want == 0 && strings.Contains(out, database) {
					t.Errorf("want %q in:\n%s", line, out)
				}
			}
		})
	}
}

// The move's own is joined, and one already joined only has its command.
func TestAFoundStoreOfTheMoveIsJoined(t *testing.T) {
	f, database, release := movedHome(t, "data/second.db")
	write(t, database+".remembered", "/old/data/second.db\n")
	said, _, problems := f.updatedFound(t, release, database)
	for _, want := range []string{"joined Centurion's store to " + database, database + "' --daemon never db backup && ",
		"An older Centurion cannot open"} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in:\n%s", want, said)
		}
	}
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	write(t, database+".unapplied", "")
	if said, _, _ = f.updatedFound(t, release, database); !strings.Contains(said, database+"' --daemon never db backup && ") {
		t.Fatal(said)
	}
}

// What is said of a second database speaks of that database alone.
func TestASecondDatabaseIsNotSaidToStopEveryService(t *testing.T) {
	f, database, release := movedHome(t, "data/second.db")
	write(t, database+".remembered", "/old/data/second.db\n")
	write(t, database+".unfinished", `[{"id":"run-s","state":"waiting_user","principal":"local"}]`)
	said, _, problems := f.updatedFound(t, release, database)
	all := said + "\n" + strings.Join(problems, "\n")
	if !strings.Contains(all, "no Centurion background service starts for "+database) || len(problems) != 1 ||
		strings.Contains(all, "background service cannot start") || strings.Contains(all, "daemon cannot start") {
		t.Fatalf("%q:\n%s", problems, said)
	}
}

// A folder that could not be searched is said, and the setup is not called
// sound for what was not seen.
func TestAFolderThatCouldNotBeSearchedIsSaid(t *testing.T) {
	f, _, release := movedHome(t, "data/second.db")
	*f.said = nil
	in := f.installer(release)
	in.Unread = []string{"/x/closed: permission denied"}
	res, err := in.Install(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r, err := in.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, said := range []string{strings.Join(res.Closing, "\n"), strings.Join(r.Problems, "\n")} {
		if !strings.Contains(said, "/x/closed: permission denied") {
			t.Error(said)
		}
	}
}
