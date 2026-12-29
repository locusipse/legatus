package install

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func killAt(t *testing.T, step string, f func() error) {
	t.Helper()
	old := reached
	reached = func(s string) error {
		if s == step {
			return errKilled
		}
		return nil
	}
	err := f()
	reached = old
	if !errors.Is(err, errKilled) {
		t.Fatal(err)
	}
}

func twoReleases(t *testing.T) fixture {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	f.install(t, "2", schema("2", 2))
	f.run(t, 2, "b")
	return f
}

func (f fixture) everywhere(t *testing.T) string {
	out := "live: " + runs(t, f.path(engine))
	return out + " | before: " + strings.Join(f.kept(t, beforeUpdate), ",") + " | aside: " + strings.Join(f.kept(t, setAside), ",")
}

// kill during going back, then work goes on with release 2, then any install.
func TestWorkDoneAfterAKillIsKept(t *testing.T) {
	for _, step := range []string{"restoring", "restored"} {
		t.Run(step, func(t *testing.T) {
			f := twoReleases(t)
			killAt(t, step, func() error { return f.to(t, "1", schema("1", 1)) })
			database(t, f.path(engine), "INSERT INTO runs VALUES('LATER')")
			f.install(t, "2", schema("2", 2))
			got := f.everywhere(t)
			t.Log(got, "\n", strings.Join(*f.said, "\n"))
			if !strings.Contains(got, "LATER") {
				t.Error("the run made after the kill is lost")
			}
		})
	}
}

// The database named by the environment at the update, not at going back.
func TestACopyOfAnotherDatabaseIsNotTaken(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "home")
	other := filepath.Join(t.TempDir(), "other.db")
	database(t, other, "INSERT INTO runs VALUES('OTHER')")
	t.Setenv("CENTURION_DATABASE", other)
	f.install(t, "2", schema("2", 2))
	t.Setenv("CENTURION_DATABASE", "")
	t.Log(f.everywhere(t))
	err := f.to(t, "1", schema("1", 1))
	t.Log(err, f.everywhere(t))
	if strings.Contains(runs(t, f.path(engine)), "OTHER") {
		t.Error("another database was put in the home's place")
	}
}

// The database file is a link to another volume.
func TestALinkedDatabaseStaysALink(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	real := filepath.Join(t.TempDir(), "big.db")
	database(t, real, "INSERT INTO runs VALUES('a')")
	if err := os.Symlink(real, f.path(engine)); err != nil {
		t.Fatal(err)
	}
	f.install(t, "2", schema("2", 2))
	database(t, real, "INSERT INTO runs VALUES('b')")
	err := f.to(t, "1", schema("1", 1))
	st, _ := os.Lstat(f.path(engine))
	t.Log(err, st.Mode(), f.everywhere(t), "real:", runs(t, real))
	if st.Mode()&os.ModeSymlink == 0 {
		t.Error("link replaced by a file")
	}
}

// The newer Centurion is used between going back's copy and the switch.
func TestWorkOfTheNewerBeforeTheOlderInstallsIsSetAside(t *testing.T) {
	f := twoReleases(t)
	in := f.installer(releaseDir(t, "1", schema("1", 1)))
	write(t, in.Self, "another lgs")
	if _, err := in.Install(t.Context()); !errors.Is(err, ErrRestart) {
		t.Fatal(err)
	}
	f.run(t, 2, "x") // release 2's centurion, still the installed one
	older := f.installer(releaseDir(t, "1", schema("1", 1)))
	older.Restarted = true
	_, err := older.Install(t.Context())
	d, _ := older.databases()
	v := userVersion(t, d.Engine)
	t.Log(err, f.everywhere(t), "| schema:", v)
	if err != nil || v != 1 {
		t.Error("release 1 is installed over a database it refuses")
	}
}

// Going back handed over, and the older lgs cannot install: what then?
func TestAHandOverThatStopsChangesNoDatabase(t *testing.T) {
	f := twoReleases(t)
	in := f.installer(releaseDir(t, "1", schema("1", 1)))
	write(t, in.Self, "another lgs")
	if _, err := in.Install(t.Context()); !errors.Is(err, ErrRestart) {
		t.Fatal(err)
	}
	*f.said = nil
	write(t, in.Self, program)
	f.install(t, "2", schema("2", 2)) // the person stays on 2
	f.has(t, "a b")
}

// A write that fails while the copy is put in place.
func TestAPutThatCannotWriteLeavesTheFiles(t *testing.T) {
	f := twoReleases(t)
	in := f.installer("")
	d, _ := in.databases()
	aside, err := in.makeCopy(t.Context(), d, opener{Release: "2", Centurion: "2"}, setAside)
	if err != nil {
		t.Fatal(err)
	}
	all, _ := in.copies()
	var from string
	for _, c := range all {
		if c.Kind == beforeUpdate {
			from = c.dir
		}
	}
	os.Chmod(f.path("centurion/data"), 0o755)
	// An unreadable source stands for a write that fails.
	os.Chmod(filepath.Join(from, engineCopy), 0)
	_ = aside
	err = in.put(t.Context(), &restore{From: opener{"2", "2"}, To: opener{"1", "1"}, Copy: from, Databases: d}, from)
	_, wal := os.Stat(d.Engine + "-wal")
	t.Log("put:", err, "wal:", wal)
	if wal != nil {
		t.Error("the write-ahead log is gone and the old file stands")
	}
}

// A person's approval of a workflow whose name starts with lgs-.
func TestAPersonsGrantWithOurPrefixStays(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	p := f.path("centurion/config.toml")
	mine := "\n[grant_program.\"lgs-tools/build make\"]\npath = \"/usr/bin/make\"\nworkflow = \"lgs-tools/build@1\"\ndigest = \"" + strings.Repeat("a", 64) + "\"\n"
	write(t, p, f.config(t)+mine)
	f.install(t, "1", schema("1", 1))
	if !strings.Contains(f.config(t), "lgs-tools/build") {
		t.Error("a repeated install removed the person's approval")
	}
}

// Forward again: is the person told of the runs that were set aside?
func TestGoingForwardNamesWhatWasSetAside(t *testing.T) {
	f := twoReleases(t)
	f.install(t, "1", schema("1", 1))
	*f.said = nil
	f.install(t, "2", schema("2", 2))
	t.Log(f.everywhere(t))
	if said := strings.Join(*f.said, "\n"); !strings.Contains(said, "set-aside") || !strings.Contains(said, "https://") {
		t.Error("run b is hidden and nothing is said")
	}
}

func userVersion(t *testing.T, p string) (n int) {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+p+"?mode=ro")
	if err == nil {
		defer db.Close()
		err = db.QueryRow("PRAGMA user_version").Scan(&n)
	}
	if err != nil {
		t.Fatal(err)
	}
	return n
}
