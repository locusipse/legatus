package install

import (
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
	res, err := f.installer(releaseDir(t, "1", full("1"))).Install(t.Context())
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
	if said := strings.Join(res.Closing, "\n"); !strings.Contains(said, "1 unfinished run(s)") || !strings.Contains(said, "no other copy of this home") {
		t.Fatal(said)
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
