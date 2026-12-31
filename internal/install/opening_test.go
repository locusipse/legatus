package install

import (
	"os"
	"path/filepath"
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
	write(t, f.path("centurion/runs.txt"), "R-1  wait  waiting\n")
	*f.said = nil
	said := f.closing(t, "2")
	if got := read(t, f.path("centurion/migrated")); !strings.HasPrefix(got, "release=2 ") || strings.Count(got, "\n") != 1 {
		t.Error(got)
	}
	if !strings.Contains(said, "backed up Centurion's database") {
		t.Error(said)
	}
	for _, want := range []string{"runs that have not ended:\n  R-1 wait waiting", "lgs started none of them", "'lgs follow <run>'"} {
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
			t.Setenv("FAKE_DB_FAIL", "backup")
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
			t.Setenv("FAKE_DB_FAIL", "migrate")
			f.install(t, "2", schema("2", 2))
			t.Setenv("FAKE_DB_FAIL", "")
			f.install(t, "1", schema("1", 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", schema("1", 1))
			do(t, f)
			if exists(f.path("centurion/migrated")) {
				t.Error("opened")
			}
		})
	}
}

// A database that could not be opened, or an update that was cut off before it
// was, is said with the backup and the way back, and running the update again
// backs it up and opens it.
func TestOpeningThatFailsIsTriedAgain(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	t.Setenv("FAKE_DB_FAIL", "migrate")
	said := f.closing(t, "2")
	made, err := filepath.Glob(f.path("centurion/data/backups/*"))
	if err != nil || len(made) != 1 {
		t.Fatal(made, err)
	}
	for _, want := range []string{"could not open the database", "busy", "'lgs update' to try again", made[0], "'lgs update --release <name>'"} {
		if !strings.Contains(said, want) {
			t.Error(want, "is not said:\n"+said)
		}
	}
	// Never without a backup that was just made.
	t.Setenv("FAKE_DB_FAIL", "backup")
	if err := f.to(t, "2", schema("2", 2)); err == nil || exists(f.path("centurion/migrated")) {
		t.Fatal("opened without a backup", err)
	}
	t.Setenv("FAKE_DB_FAIL", "")
	f.install(t, "2", schema("2", 2))
	if !exists(f.path("centurion/migrated")) {
		t.Error(strings.Join(*f.said, "\n"))
	}
}

func TestAnUpdateCutOffBeforeOpeningGoesOn(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	was := reached
	reached = func(s string) error {
		if s == "open" {
			return errKilled
		}
		return nil
	}
	t.Cleanup(func() { reached = was })
	f.install(t, "2", schema("2", 2))
	reached = was
	if exists(f.path("centurion/migrated")) {
		t.Fatal("opened")
	}
	f.install(t, "2", schema("2", 2))
	if !exists(f.path("centurion/migrated")) {
		t.Error(strings.Join(*f.said, "\n"))
	}
}

// A daemon that served the database is stopped for the update, and the update
// says so and does not start one.
func TestAnUpdateSaysThatItStoppedADaemon(t *testing.T) {
	f := newFixture(t)
	with := schema("1", 1)
	with["centurion"]["bin/centurion"] = strings.Replace(with["centurion"]["bin/centurion"], "#!/bin/sh\n", `#!/bin/sh
case "$*" in
"--daemon join --json serve status") echo '{"served":true,"daemon":{"pid":1,"mode":"on_demand","reason":"none","holds":[]}}'; exit 0 ;;
"--daemon join --json serve stop") : >"$CENTURION_HOME/stop"
  # Like the real one, it returns once the daemon has let go.
  while [ ! -f "$CENTURION_HOME/gone" ]; do /bin/sleep 0.02; done; exit 0 ;;
esac
`, 1)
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

// An update after one that could not open the database names what waits, also
// when the backup of the first is gone: it makes one of its own.
func TestASecondUpdateNamesWhatWaits(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	write(t, f.path("centurion/runs.txt"), "R-1  wait  waiting\n")
	t.Setenv("FAKE_DB_FAIL", "migrate")
	f.install(t, "2", schema("2", 2))
	t.Setenv("FAKE_DB_FAIL", "")
	if err := os.RemoveAll(f.path("centurion/data/backups")); err != nil {
		t.Fatal(err)
	}
	said := f.closing(t, "2")
	if !exists(f.path("centurion/migrated")) || !strings.Contains(said, "R-1 wait waiting") {
		t.Error(said)
	}
}

// Centurion writes its version before it migrates: cut off in between, the
// database reads as brought up to date and is not. The next update does it.
func TestACutOffMigrationIsTakenUp(t *testing.T) {
	for name, without := range map[string]bool{"with the backup that is there": false, "after a new backup": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", schema("1", 1))
			f.run(t, 1, "a")
			write(t, f.path("centurion/runs.txt"), "R-1  wait  waiting\n")
			t.Setenv("FAKE_DB_FAIL", "cut")
			f.install(t, "2", schema("2", 2))
			t.Setenv("FAKE_DB_FAIL", "")
			checked, err := f.installer(releaseDir(t, "2", schema("2", 2))).Check(t.Context())
			if err != nil || !strings.Contains(strings.Join(checked.Problems, "\n"), "not brought up to date") {
				t.Error(checked.Problems, err)
			}
			want := 1
			if without {
				if err := os.RemoveAll(f.path("centurion/data/backups")); err != nil {
					t.Fatal(err)
				}
			}
			said := f.closing(t, "2")
			if exists(f.path(engine+".unapplied")) || !strings.Contains(said, "R-1 wait waiting") {
				t.Error(said)
			}
			if got := f.backups(t, backedUpKind); len(got) != want {
				t.Error(got)
			}
			checked, err = f.installer(releaseDir(t, "2", schema("2", 2))).Check(t.Context())
			if err != nil || strings.Contains(strings.Join(checked.Problems, "\n"), "brought up to date") {
				t.Error(checked.Problems, err)
			}
		})
	}
}

// What db backup says beside its answer, such as which backups it removed, is
// passed on.
func TestWhatABackupSaysIsPassedOn(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	t.Setenv("FAKE_DB_SAYS", "removed /b/000001, which this backup replaces")
	if said := f.closing(t, "2"); !strings.Contains(said, "removed /b/000001, which this backup replaces") {
		t.Error(said)
	}
}

// A migration that failed before it wrote its version is named by check too.
func TestCheckNamesAMigrationThatFailed(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	write(t, f.path("centurion/data/centurion.db.unapplied"), "")
	t.Setenv("FAKE_DB_FAIL", "migrate")
	f.install(t, "2", schema("2", 2))
	checked, err := f.installer(releaseDir(t, "2", schema("2", 2))).Check(t.Context())
	if err != nil || !strings.Contains(strings.Join(checked.Problems, "\n"), "not brought up to date") {
		t.Error(checked.Problems, err)
	}
}
