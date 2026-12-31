package install

import (
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// closing installs release rel and returns all it says, the end last.
func (f fixture) closing(t *testing.T, rel string) string {
	t.Helper()
	*f.said = nil
	res, err := f.installer(releaseDir(t, rel, schema(rel, 0))).Install(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(append(slices.Clone(*f.said), res.Closing...), "\n")
}

// The database of an earlier Centurion is opened only after a copy of it, and
// the runs that wait are named.
func TestAnUpdateOpensTheDatabaseAfterACopy(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	write(t, f.path("centurion/runs.json"), `[{"id":"R-1","status":"waiting"}]`)
	*f.said = nil
	said := f.closing(t, "2")
	if got := read(t, f.path("centurion/migrated")); !strings.HasPrefix(got, "release=2 ") || strings.Count(got, "\n") != 1 {
		t.Error(got)
	}
	if exists(f.path(copiesDir+"/"+unopenedName)) || !strings.Contains(said, "kept Centurion's database") {
		t.Error(said)
	}
	for _, want := range []string{"runs that have not ended: R-1 (waiting)", "lgs started none of them", "'lgs follow <run>'"} {
		if !strings.Contains(said, want) {
			t.Error(want, "is not said:\n"+said)
		}
	}
	if strings.Contains(said, "daemon was running") {
		t.Error("no daemon served:", said)
	}
}

func TestNothingIsOpenedWithoutACopy(t *testing.T) {
	for name, do := range map[string]func(*testing.T, fixture){
		"no database": func(t *testing.T, f fixture) { f.install(t, "2", schema("2", 2)) },
		"the same Centurion": func(t *testing.T, f fixture) {
			f.run(t, 1, "a")
			f.install(t, "1", schema("1", 1))
		},
		"a copy that fails": func(t *testing.T, f fixture) {
			f.run(t, 1, "a")
			old := freeSpace
			freeSpace = func(string) (uint64, error) { return 1000, nil }
			t.Cleanup(func() { freeSpace = old })
			if err := f.to(t, "2", schema("2", 2)); err == nil {
				t.Fatal("updated")
			}
		},
		"a switch that fails": func(t *testing.T, f fixture) {
			f.run(t, 1, "a")
			afterSwitchFails(t)
			if err := f.to(t, "2", schema("2", 2)); err == nil {
				t.Fatal("updated")
			}
		},
		"going back": func(t *testing.T, f fixture) {
			f.run(t, 1, "a")
			t.Setenv("FAKE_NO_MIGRATE", "1")
			f.install(t, "2", schema("2", 2))
			t.Setenv("FAKE_NO_MIGRATE", "")
			f.install(t, "1", schema("1", 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", schema("1", 1))
			do(t, f)
			if exists(f.path("centurion/migrated")) || exists(f.path(copiesDir+"/"+unopenedName)) {
				t.Error("opened, or owed to be")
			}
		})
	}
}

// A database that could not be opened, or an update that was cut off before it
// was, is said with the copy and the way back, and running the update again
// opens it.
func TestOpeningThatFailsIsTriedAgain(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	t.Setenv("FAKE_NO_MIGRATE", "1")
	said := f.closing(t, "2")
	all, err := f.installer("").copies()
	if err != nil || len(all) != 1 {
		t.Fatal(all, err)
	}
	for _, want := range []string{"could not open the database", "busy", "'lgs update' to try again", all[0].dir, "'lgs update --release 1' goes back"} {
		if !strings.Contains(said, want) {
			t.Error(want, "is not said:\n"+said)
		}
	}
	t.Setenv("FAKE_NO_MIGRATE", "")
	f.install(t, "2", schema("2", 2))
	if !exists(f.path("centurion/migrated")) || exists(f.path(copiesDir+"/"+unopenedName)) {
		t.Error(strings.Join(*f.said, "\n"))
	}
}

// An update that is cut off before the database was opened leaves that owed,
// and one that then changes nothing does not forget it.
func TestAnUpdateCutOffBeforeOpeningGoesOn(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	old := reached
	reached = func(s string) error {
		if s == "open" {
			return errKilled
		}
		return nil
	}
	t.Cleanup(func() { reached = old })
	f.install(t, "2", schema("2", 2))
	reached = old
	if exists(f.path("centurion/migrated")) || !exists(f.path(copiesDir+"/"+unopenedName)) {
		t.Fatal("not left owed")
	}
	switchFailsAt(t, "shares")
	if err := f.to(t, "3", schema("3", 3)); err == nil {
		t.Fatal("updated")
	}
	if !exists(f.path(copiesDir + "/" + unopenedName)) {
		t.Fatal("forgotten")
	}
	reached = old
	f.install(t, "2", schema("2", 2))
	if !exists(f.path("centurion/migrated")) || exists(f.path(copiesDir+"/"+unopenedName)) {
		t.Error(strings.Join(*f.said, "\n"))
	}
}

// A daemon that served the database is stopped for the update, and the update
// says so and does not start one.
func TestAnUpdateSaysThatItStoppedADaemon(t *testing.T) {
	f := newFixture(t)
	with := schema("1", 1)
	with["centurion"]["bin/centurion"] = `#!/bin/sh
case "$*" in
"--daemon join --json serve status") echo '{"served":true,"daemon":{"pid":1,"mode":"on_demand","reason":"none","holds":[]}}' ;;
"--daemon join --json serve stop") : >"$CENTURION_HOME/stop"
  # Like the real one, it returns once the daemon has let go.
  while [ ! -f "$CENTURION_HOME/gone" ]; do /bin/sleep 0.02; done ;;
esac
`
	f.install(t, "1", with)
	f.run(t, 1, "a")
	lock, err := os.OpenFile(f.path(engine+".serve.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	let := make(chan struct{})
	go func() {
		defer close(let)
		defer func() {
			lock.Close()
			_ = os.WriteFile(f.path("centurion/gone"), nil, 0o600)
		}()
		for !exists(f.path("centurion/stop")) {
			select {
			case <-done:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	said := f.closing(t, "2")
	close(done)
	<-let
	if !strings.Contains(said, "was running before and is stopped") {
		t.Error(said)
	}
}

// The copy that was made is what allows it: with it gone nothing is opened.
func TestNothingIsOpenedWhenTheCopyIsGone(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	t.Setenv("FAKE_NO_MIGRATE", "1")
	f.install(t, "2", schema("2", 2))
	t.Setenv("FAKE_NO_MIGRATE", "")
	all, err := f.installer("").copies()
	if err != nil || len(all) != 1 {
		t.Fatal(all, err)
	}
	if err := os.RemoveAll(all[0].dir); err != nil {
		t.Fatal(err)
	}
	said := f.closing(t, "2")
	if exists(f.path("centurion/migrated")) || !strings.Contains(said, "is not there") {
		t.Error(said)
	}
}
