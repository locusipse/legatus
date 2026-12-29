package install

import (
	"database/sql"
	"errors"
	"os"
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

// kept are the finished copies of a kind, as "<release>: <runs>".
func (f fixture) kept(t *testing.T, kind string) []string {
	t.Helper()
	all, err := f.installer("").copies()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range all {
		if c.Kind == kind {
			out = append(out, c.Release+": "+runs(t, filepath.Join(c.dir, engineCopy)))
		}
	}
	slices.Sort(out)
	return out
}

func (f fixture) to(t *testing.T, rel string, comps fake.Components) error {
	t.Helper()
	_, err := f.installer(releaseDir(t, rel, comps)).Install(t.Context())
	return err
}

// An update to another Centurion keeps a copy of both databases, with what was
// only in their write-ahead logs. Going back to a release that cannot open what
// stands puts the copy in place and sets the newer files aside, and going
// forward again takes up what stands. No copy is removed.
func TestGoingBackTakesTheCopyAndLosesNothing(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	f.install(t, "2", schema("2", 2))
	if got, want := f.kept(t, beforeUpdate), []string{"1: a"}; !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	f.run(t, 2, "b") // the new release has migrated and run
	f.install(t, "1", schema("1", 1))
	f.has(t, "a")
	if got, want := f.kept(t, setAside), []string{"2: a b"}; !slices.Equal(got, want) {
		t.Errorf("set aside: %q", got)
	}
	if said := strings.Join(*f.said, "\n"); !strings.Contains(said, "is now as it was before the update from release 1") || !strings.Contains(said, "open again") {
		t.Error(said)
	}
	f.run(t, 1, "c")
	f.install(t, "2", schema("2", 2))
	f.has(t, "a c")
	f.run(t, 2, "d")
	f.install(t, "3", schema("3", 3))
	if got, want := f.kept(t, beforeUpdate), []string{"1: a", "1: a c", "2: a c d"}; !slices.Equal(got, want) {
		t.Errorf("before updates: %q", got)
	}
	if got, want := f.kept(t, setAside), []string{"2: a b"}; !slices.Equal(got, want) {
		t.Errorf("set aside: %q", got)
	}
	f.run(t, 3, "e")
	// The newest copy of release 1 is the one that is taken.
	f.install(t, "1", schema("1", 1))
	f.has(t, "a c")
	if err := f.installer("").Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.kept(t, setAside); len(got) != 2 {
		t.Errorf("uninstall left %q", got)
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

// Releases with one Centurion share the databases: no copy is made between
// them, and going back keeps what stands. A copy made before the update from
// one of them serves the others.
func TestReleasesWithOneCenturionShareTheDatabase(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	two := sameCenturion(t, releaseDir(t, "2", schema("2", 1)), "2", "1")
	if _, err := f.installer(two).Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.run(t, 1, "b")
	f.install(t, "1", schema("1", 1))
	f.has(t, "a b")
	if got := append(f.kept(t, beforeUpdate), f.kept(t, setAside)...); len(got) != 0 {
		t.Errorf("%q", got)
	}
	if _, err := f.installer(two).Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.install(t, "3", schema("3", 3))
	f.run(t, 3, "c")
	f.install(t, "1", schema("1", 1))
	f.has(t, "a b")
}

// What is stored can change with no change of schema: an older release with
// another Centurion gets the copy also when it would open what stands.
func TestGoingBackTakesTheCopyAlsoWhenTheSchemaDidNotChange(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	f.install(t, "2", schema("2", 1))
	f.run(t, 1, "b")
	f.install(t, "1", schema("1", 1))
	f.has(t, "a")
	if got, want := f.kept(t, setAside), []string{"2: a b"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// uninstall keeps the data, and which release opened it: an install after it
// copies the database, or takes the copy, as an update does.
func TestAnInstallAfterUninstallKeepsAndTakesCopies(t *testing.T) {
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
	if got, want := f.kept(t, beforeUpdate), []string{"1: a"}; !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	f.run(t, 2, "b")
	uninstall()
	f.install(t, "1", schema("1", 1))
	f.has(t, "a")
}

// A database nothing says anything of is copied before a release opens it.
func TestADatabaseOfNoKnownReleaseIsCopied(t *testing.T) {
	f := newFixture(t)
	f.run(t, 1, "a")
	f.install(t, "2", schema("2", 2))
	if got, want := f.kept(t, beforeUpdate), []string{": a"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// A store that alone is newer counts as much as the engine's database.
func TestGoingBackTakesTheCopyForANewerStore(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	f.install(t, "2", schema("2", 2))
	database(t, f.path(store), "PRAGMA user_version = 2", "INSERT INTO runs VALUES('b')")
	f.install(t, "1", schema("1", 1))
	f.has(t, "a")
}

func TestGoingBackWithoutACopyIsRefused(t *testing.T) {
	f := newFixture(t)
	f.install(t, "2", schema("2", 2))
	f.run(t, 2, "a")
	before := f.files(t)
	err := f.to(t, "1", schema("1", 2))
	wantError(t, err, "release 1 has another Centurion than the one that last opened Centurion's database")
	wantError(t, err, "nothing was changed")
	if after := f.files(t); after != before {
		t.Errorf("changed:\n%s\nwas:\n%s", after, before)
	}
}

// An update that cannot keep the copy changes nothing.
func TestAnUpdateWithoutACopyChangesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(*testing.T, fixture)
		want  string
	}{
		"no space": {func(t *testing.T, _ fixture) {
			old := freeSpace
			freeSpace = func(string) (uint64, error) { return 1000, nil }
			t.Cleanup(func() { freeSpace = old })
		}, "needs 2 MB"},
		"a copy that fails": {func(t *testing.T, _ fixture) { switchFailsAt(t, "copy") }, "disk full"},
		"a damaged database": {func(t *testing.T, f fixture) {
			write(t, f.path(store), "not a database, and long enough to be read as one: "+strings.Repeat("x", 4096))
		}, "nothing was changed"},
		"a run without a daemon": {func(t *testing.T, f fixture) {
			held(t, f.path(engine+".centuriond.lock"))
		}, "a run is at work"},
		"a daemon that does not answer": {func(t *testing.T, f fixture) {
			held(t, f.path(engine+".serve.lock"))
		}, "cannot stop the daemon of Centurion"},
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
			if entries, _ := os.ReadDir(f.path(copiesDir)); len(entries) != 0 {
				t.Errorf("left %v", entries)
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

// A copy that a killed run left unfinished is never taken, and is removed.
func TestAKilledCopyIsNotACopy(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	old := reached
	reached = func(s string) error {
		if s == "copy" {
			return errKilled
		}
		return nil
	}
	err := f.to(t, "2", schema("2", 2))
	reached = old
	if !errors.Is(err, errKilled) {
		t.Fatal(err)
	}
	if got := f.kept(t, beforeUpdate); len(got) != 0 {
		t.Fatalf("%q", got)
	}
	f.install(t, "2", schema("2", 2))
	if entries, _ := os.ReadDir(f.path(copiesDir)); len(entries) != 1 {
		t.Errorf("%v", entries)
	}
	f.has(t, "a")
}

// Killed at any point of going back, the next run ends it: no run is lost and
// no file holds a mix.
func TestGoingBackSurvivesAKill(t *testing.T) {
	for _, step := range []string{"aside-copied", "restoring", "restored"} {
		t.Run(step, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", schema("1", 1))
			f.run(t, 1, "a")
			f.install(t, "2", schema("2", 2))
			f.run(t, 2, "b")
			old := reached
			reached = func(s string) error {
				if s == step {
					return errKilled
				}
				return nil
			}
			err := f.to(t, "1", schema("1", 1))
			reached = old
			if !errors.Is(err, errKilled) {
				t.Fatal(err)
			}
			dir := releaseDir(t, "1", schema("1", 1))
			if step != "aside-copied" && !strings.Contains(f.problems(t, dir), "did not finish") {
				t.Error("check says nothing of it")
			}
			f.install(t, "1", schema("1", 1))
			f.has(t, "a")
			if got := f.kept(t, setAside); len(got) == 0 || got[len(got)-1] != "2: a b" {
				t.Errorf("set aside: %q", got)
			}
			if _, err := os.Stat(f.path(copiesDir + "/" + restoreName)); err == nil {
				t.Error("the journal stays")
			}
		})
	}
}

// Going back that then fails puts what stood back.
func TestAFailedGoingBackPutsTheDatabaseBack(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	f.install(t, "2", schema("2", 2))
	f.run(t, 2, "b")
	switchFailsAt(t, "folders")
	wantError(t, f.to(t, "1", schema("1", 1)), "disk full")
	f.has(t, "a b")
}

// A newer lgs checks what the database needs before the older one takes over,
// and puts the copy in place once it has installed, or nothing if it has not.
func TestGoingBackThroughAnOlderLgs(t *testing.T) {
	for _, installs := range []bool{true, false} {
		t.Run(strconv.FormatBool(installs), func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", schema("1", 1))
			f.run(t, 1, "a")
			f.install(t, "2", schema("2", 2))
			f.run(t, 2, "b")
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
			if _, err := os.Stat(f.path(copiesDir + "/" + restoreName)); err == nil {
				t.Error("the journal stays")
			}
		})
	}
}

// files is the snapshot of the home without SQLite's shared memory, which
// reading a database writes, and the lock files of a daemon.
func (f fixture) files(t *testing.T) string {
	t.Helper()
	return strings.Join(slices.DeleteFunc(strings.Split(f.snapshot(t), "\n"), func(l string) bool {
		return strings.Contains(l, "-shm ") || strings.Contains(l, ".lock ") || strings.Contains(l, "centurion/calls") || strings.Contains(l, copiesDir)
	}), "\n")
}
