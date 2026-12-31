package install

import (
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"

	fake "github.com/locusipse/legatus/internal/fakerelease"
)

// schema is release rel, whose Centurion opens databases up to schema n.
func schema(rel string, _ int) fake.Components { return full(rel) }

// database runs statements on the SQLite file at p. The connection stays open
// until the test ends, so what it wrote is still in the write-ahead log.
func database(t *testing.T, p string, statements ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	for _, s := range append([]string{"PRAGMA journal_mode = WAL", "PRAGMA wal_autocheckpoint = 0", "CREATE TABLE IF NOT EXISTS runs(id TEXT)"}, statements...) {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
}

// runs are the rows of the database at p.
func runs(t *testing.T, p string) string {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+p+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query("SELECT id FROM runs ORDER BY id")
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	return strings.Join(out, " ")
}

const (
	engine = "centurion/data/centurion.db"
	store  = "centurion/data/centurion-store.db"
)

// run adds a run to both databases, and has them as a Centurion of schema n
// leaves them.
func (f fixture) run(t *testing.T, n int, id string) {
	t.Helper()
	for _, p := range []string{engine, store} {
		database(t, f.path(p), "PRAGMA user_version = "+strconv.Itoa(n), "INSERT INTO runs VALUES('"+id+"')")
	}
}

// has says which runs both databases hold.
func (f fixture) has(t *testing.T, want string) {
	t.Helper()
	for _, p := range []string{engine, store} {
		if got := runs(t, f.path(p)); got != want {
			t.Errorf("%s holds %q, not %q", p, got, want)
		}
	}
}

// backups are those Centurion keeps, as "<version>: <runs>", of a kind: a
// backup's "version" or what a restore "set-aside".
func (f fixture) backups(t *testing.T, kind string) []string {
	t.Helper()
	marks, err := filepath.Glob(f.path("centurion/data/backups/*/" + kind))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range marks {
		out = append(out, strings.TrimSpace(read(t, m))+": "+runs(t, filepath.Join(filepath.Dir(m), "engine.db")))
	}
	slices.Sort(out)
	return out
}

func (f fixture) to(t *testing.T, rel string, comps fake.Components) error {
	t.Helper()
	_, err := f.installer(releaseDir(t, rel, comps)).Install(t.Context())
	return err
}

// errKilled marks an error a test injects for a process that dies.
var errKilled = errors.New("killed")

const (
	backedUpKind = "version"
	asideKind    = "set-aside"
)

// noDB makes the releases named lack the db commands, as a published Centurion
// does.
func noDB(t *testing.T, releases string) { t.Setenv("FAKE_NO_DB", releases) }

// An update has the new Centurion back up what the old one used, and going back
// has it put that backup in place. The older Centurion needs no db command.
func TestAnUpdateBacksUpAndGoingBackPutsItBack(t *testing.T) {
	noDB(t, "1")
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	*f.said = nil
	f.install(t, "2", schema("2", 2))
	if got, want := f.backups(t, backedUpKind), []string{"1: a"}; !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	if said := strings.Join(*f.said, "\n"); !strings.Contains(said, "backed up Centurion's database, as Centurion 1 used it") {
		t.Error(said)
	}
	f.run(t, 2, "b")
	*f.said = nil
	f.install(t, "1", schema("1", 1))
	f.has(t, "a")
	if got, want := f.backups(t, asideKind), []string{"2: a b"}; !slices.Equal(got, want) {
		t.Errorf("set aside: %q", got)
	}
	said := strings.Join(*f.said, "\n")
	for _, want := range []string{"is now as it was backed up in", "what stood in"} {
		if !strings.Contains(said, want) {
			t.Error(want, "is not said:\n"+said)
		}
	}
	// What going back means is said before anything is switched.
	means, _, _ := strings.Cut(said, "moved from release")
	means, _, _ = strings.Cut(means, "lgs: 2 -> 1")
	for _, want := range []string{"backed up on 2026-01-02T03:04:05Z", "are not shown", "is open again"} {
		if !strings.Contains(means, want) {
			t.Error(want, "is not said before the switch:\n"+said)
		}
	}
	f.run(t, 1, "c")
	f.install(t, "2", schema("2", 2))
	f.has(t, "a c")
	if got := f.backups(t, backedUpKind); !slices.Contains(got, "1: a c") {
		t.Errorf("%q", got)
	}
}

// sameCenturion makes release rel of dir one that has the Centurion of version.
func sameCenturion(t *testing.T, dir, rel, version string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "release.txt"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(data), "asset centurion "+rel+" ", "asset centurion "+version+" ", 1)
	write(t, filepath.Join(dir, "release.txt"), text)
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(sums), "\n")
	write(t, filepath.Join(dir, "SHA256SUMS"), fake.Sum([]byte(text))+"  release.txt\n"+rest)
	return dir
}

// Releases with one Centurion share the databases: nothing is backed up between
// them, and going back keeps what stands.
func TestReleasesWithOneCenturionShareTheDatabase(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	other := schema("2", 1)
	other["centurion"] = schema("1", 1)["centurion"]
	two := sameCenturion(t, releaseDir(t, "2", other), "2", "1")
	if _, err := f.installer(two).Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.run(t, 1, "b")
	f.install(t, "1", schema("1", 1))
	f.has(t, "a b")
	if got := append(f.backups(t, backedUpKind), f.backups(t, asideKind)...); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

// After an uninstall the next install asks Centurion what used the database. A
// release without the db commands cannot, and lgs says so and leaves it.
func TestAnInstallAfterUninstall(t *testing.T) {
	for _, without := range []bool{false, true} {
		t.Run(strconv.FormatBool(without), func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", schema("1", 1))
			f.run(t, 1, "a")
			uninstall := func() {
				t.Helper()
				if err := f.installer("").Uninstall(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			uninstall()
			f.install(t, "2", schema("2", 2))
			if got, want := f.backups(t, backedUpKind), []string{"1: a"}; !slices.Equal(got, want) {
				t.Fatalf("%q", got)
			}
			f.run(t, 2, "b")
			uninstall()
			*f.said = nil
			want := "a"
			if without {
				noDB(t, "1")
				want = "a b"
			}
			f.install(t, "1", schema("1", 1))
			if said := strings.Join(*f.said, "\n"); without && !strings.Contains(said, "cannot be looked at") {
				t.Error(said)
			}
			f.has(t, want)
		})
	}
}

// A database that no Centurion wrote its version into is backed up all the same.
func TestADatabaseOfNoKnownVersionIsBackedUp(t *testing.T) {
	t.Setenv("FAKE_UNRECORDED", "unknown")
	f := newFixture(t)
	f.run(t, 1, "a")
	f.install(t, "2", schema("2", 2))
	if got, want := f.backups(t, backedUpKind), []string{"unknown: a"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// Without a backup that fits, going back is refused and nothing is moved; the
// steps that are printed work when pasted, and then going back does.
func TestGoingBackWithoutABackupIsRefused(t *testing.T) {
	// Release 2 used it, though no release here says so.
	t.Setenv("FAKE_UNRECORDED", "2")
	f := newFixture(t)
	f.install(t, "2", schema("2", 2))
	f.run(t, 2, "a")
	before := f.files(t)
	err := f.to(t, "1", schema("1", 2))
	wantError(t, err, "there is no backup that it can use")
	wantError(t, err, "nothing was changed")
	wantError(t, err, " && ")
	wantError(t, err, "a model turn under way is lost and still paid")
	if after := f.files(t); after != before {
		t.Fatalf("changed:\n%s\nwas:\n%s", after, before)
	}
	_, steps, _ := strings.Cut(err.Error(), "move the files back):\n\n")
	if out, err := exec.Command("/bin/sh", "-ec", steps).CombinedOutput(); err != nil {
		t.Fatal(err, string(out), steps)
	}
	if exists(f.path(engine)) || exists(f.path(store)) {
		t.Error("not moved")
	}
	f.install(t, "1", schema("1", 2))
	if moved, _ := filepath.Glob(f.path("centurion/data/set-aside-by-hand-*/centurion.db")); len(moved) != 1 || runs(t, moved[0]) != "a" {
		t.Error(moved)
	}
}

// A home under a link, with no store yet when it was backed up, goes back.
func TestGoingBackWithAHomeUnderALink(t *testing.T) {
	f := newFixture(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(f.home), link); err != nil {
		t.Fatal(err)
	}
	f.home = filepath.Join(link, filepath.Base(f.home))
	f.install(t, "1", schema("1", 1))
	database(t, f.path(engine), "INSERT INTO runs VALUES('a')")
	f.install(t, "2", schema("2", 2))
	database(t, f.path(store), "INSERT INTO runs VALUES('b')")
	f.install(t, "1", schema("1", 1))
	if got := runs(t, f.path(engine)); got != "a" {
		t.Error(got)
	}
}

// What cannot be put back is said before anything changes.
func TestGoingBackThatCannotWork(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(*testing.T, fixture)
		want  string
	}{
		"no room": {func(t *testing.T, _ fixture) { t.Setenv("FAKE_DB_ROOM", "false") }, "there is no room to put back"},
		"a damaged database": {func(t *testing.T, f fixture) {
			write(t, f.path(store), "damaged")
		}, "is damaged"},
		"a run without a daemon": {func(t *testing.T, f fixture) {
			held(t, f.path(engine+".centuriond.lock"))
		}, "a run is at work"},
	} {
		t.Run(name, func(t *testing.T) {
			f := twoReleases(t)
			c.spoil(t, f)
			before := f.files(t)
			wantError(t, f.to(t, "1", schema("1", 1)), c.want)
			if after := f.files(t); after != before {
				t.Errorf("changed:\n%s\nwas:\n%s", after, before)
			}
		})
	}
}

// An update whose database cannot be backed up changes nothing.
func TestAnUpdateWithoutABackupChangesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(*testing.T, fixture)
		want  string
	}{
		"a backup that fails": {func(t *testing.T, _ fixture) { t.Setenv("FAKE_DB_FAIL", "backup") }, "disk full"},
		"a damaged database": {func(t *testing.T, f fixture) {
			write(t, f.path(store), "damaged")
		}, "To go on with an empty database"},
		"a run without a daemon": {func(t *testing.T, f fixture) {
			held(t, f.path(engine+".centuriond.lock"))
		}, "a run is at work"},
		"a daemon that does not answer": {func(t *testing.T, f fixture) {
			held(t, f.path(engine+".serve.lock"))
		}, "cannot stop the daemon of Centurion"},
		"no db commands": {func(t *testing.T, _ fixture) { noDB(t, "1 2") }, "its database cannot be backed up"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", schema("1", 1))
			database(t, f.path(engine), "INSERT INTO runs VALUES('a')")
			c.spoil(t, f)
			before := f.files(t)
			err := f.to(t, "2", schema("2", 2))
			wantError(t, err, c.want)
			if after := f.files(t); after != before {
				t.Errorf("changed:\n%s\nwas:\n%s", after, before)
			}
			if got := f.backups(t, backedUpKind); len(got) != 0 {
				t.Errorf("left %v", got)
			}
		})
	}
}

// held holds the lock file at p as a process at work does.
func held(t *testing.T, p string) {
	t.Helper()
	file, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
}

// Cut off or failing at any point of going back, the same command ends it, and
// check says that something is left to do.
func TestGoingBackThatFailsIsEndedByRunningItAgain(t *testing.T) {
	for name, spoil := range map[string]func(*testing.T, fixture) error{
		"killed before the restore": func(t *testing.T, f fixture) error {
			killAt(t, "restoring", func() error { return f.to(t, "1", schema("1", 1)) })
			return nil
		},
		"a restore that is refused": func(t *testing.T, f fixture) error {
			t.Setenv("FAKE_DB_FAIL", "restore")
			return f.to(t, "1", schema("1", 1))
		},
		"a restore that stops half way": func(t *testing.T, f fixture) error {
			t.Setenv("FAKE_DB_FAIL", "half")
			return f.to(t, "1", schema("1", 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := twoReleases(t)
			if err := spoil(t, f); err != nil {
				wantError(t, err, "'lgs install --release 1' again")
			}
			t.Setenv("FAKE_DB_FAIL", "")
			dir := releaseDir(t, "1", schema("1", 1))
			if got := f.problems(t, dir); !strings.Contains(got, "did not finish") && !strings.Contains(got, "newer than the installed one") {
				t.Error("check says nothing of it:", got)
			}
			f.install(t, "1", schema("1", 1))
			f.has(t, "a")
		})
	}
}

// Going back to the newer release instead undoes a restore that stopped half
// way: what stood before it stands again.
func TestARestoreHalfWayIsUndoneByAnUpdate(t *testing.T) {
	f := twoReleases(t)
	t.Setenv("FAKE_DB_FAIL", "half")
	if err := f.to(t, "1", schema("1", 1)); err == nil {
		t.Fatal("went back")
	}
	t.Setenv("FAKE_DB_FAIL", "")
	*f.said = nil
	f.install(t, "2", schema("2", 2))
	f.has(t, "a b")
	if said := strings.Join(*f.said, "\n"); !strings.Contains(said, "putting back what stood before it") {
		t.Error(said)
	}
}

// A newer lgs checks what the database needs before the older one takes over,
// and puts the backup in place once it has installed, or nothing if it has not.
func TestGoingBackThroughAnOlderLgs(t *testing.T) {
	for _, installs := range []bool{true, false} {
		t.Run(strconv.FormatBool(installs), func(t *testing.T) {
			f := twoReleases(t)
			in := f.installer(releaseDir(t, "1", schema("1", 1)))
			write(t, in.Self, "another lgs")
			res, err := in.Install(t.Context())
			if !errors.Is(err, ErrRestart) || !res.HandBack {
				t.Fatal(res, err)
			}
			f.has(t, "a b")
			want := "a b"
			if installs {
				older := f.installer(releaseDir(t, "1", schema("1", 1)))
				older.Restarted, older.DatabaseByCaller = true, true
				write(t, older.Self, "another lgs")
				if _, err := older.Install(t.Context()); err != nil {
					t.Fatal(err)
				}
				f.has(t, "a b")
				want = "a"
			}
			if err := in.Settle(t.Context()); err != nil {
				t.Fatal(err)
			}
			f.has(t, want)
		})
	}
}

// files is the snapshot of the home without SQLite's shared memory, which
// reading a database writes, and the lock files of a daemon.
func (f fixture) files(t *testing.T) string {
	t.Helper()
	return strings.Join(slices.DeleteFunc(strings.Split(f.snapshot(t), "\n"), func(l string) bool {
		return strings.Contains(l, "-shm ") || strings.Contains(l, ".lock ") || strings.Contains(l, "centurion/calls") || strings.Contains(l, "centurion/data/backups")
	}), "\n")
}

// A damaged database stops the update, and the steps that are printed lead on.
func TestADamagedDatabaseHasAWayOut(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	write(t, f.path(store), "damaged")
	err := f.to(t, "2", schema("2", 2))
	wantError(t, err, "is damaged")
	wantError(t, err, "also one at work")
	_, steps, _ := strings.Cut(err.Error(), "move the files back):\n\n")
	if out, err := exec.Command("/bin/sh", "-ec", steps).CombinedOutput(); err != nil {
		t.Fatal(err, string(out), steps)
	}
	f.install(t, "2", schema("2", 2))
}

// A restore that had not ended is undone before going elsewhere. A refusal
// after that does not say that nothing was changed.
func TestARefusalAfterAnUndoneRestoreSaysWhatWasUndone(t *testing.T) {
	for name, c := range map[string]struct{ rel, fail string }{
		"no backup to go back to": {"0", ""},
		"a backup that fails":     {"3", "backup"},
	} {
		t.Run(name, func(t *testing.T) {
			f := twoReleases(t)
			t.Setenv("FAKE_DB_FAIL", "half")
			if err := f.to(t, "1", schema("1", 1)); err == nil {
				t.Fatal("went back")
			}
			t.Setenv("FAKE_DB_FAIL", c.fail)
			err := f.to(t, c.rel, schema(c.rel, 0))
			wantError(t, err, "was undone first")
			wantError(t, err, "nothing else was changed")
			if strings.Contains(err.Error(), "nothing was changed") {
				t.Error(err)
			}
			f.has(t, "a b")
		})
	}
}

// Where no program at hand can read the database, the steps by hand are printed
// all the same, with where the backups are, and they lead on.
func TestADatabaseNothingCanReadHasAWayOut(t *testing.T) {
	noDB(t, "1 2")
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	database(t, f.path(engine), "INSERT INTO runs VALUES('a')")
	err := f.to(t, "2", schema("2", 2))
	wantError(t, err, "its database cannot be backed up")
	wantError(t, err, f.path("centurion/data/backups/centurion.db"))
	_, steps, ok := strings.Cut(err.Error(), "move the files back):\n\n")
	if !ok {
		t.Fatal(err)
	}
	if out, err := exec.Command("/bin/sh", "-ec", steps).CombinedOutput(); err != nil {
		t.Fatal(err, string(out), steps)
	}
	f.install(t, "2", schema("2", 2))
	if moved, _ := filepath.Glob(f.path("centurion/data/set-aside-by-hand-*/centurion.db")); len(moved) != 1 || runs(t, moved[0]) != "a" {
		t.Error(moved)
	}
}
