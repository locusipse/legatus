package install

import (
	"os"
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
