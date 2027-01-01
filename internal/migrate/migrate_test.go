package migrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
	services "github.com/locusipse/legatus/internal/faketools"
	"github.com/locusipse/legatus/internal/fetch"
	"github.com/locusipse/legatus/internal/folders"
	"github.com/locusipse/legatus/internal/install"
	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/testenv"
)

func TestMain(m *testing.M) {
	services.Main()
	testenv.Clear()
	os.Exit(m.Run())
}

const plat = "testos-testarch"

type fixture struct {
	t                  *testing.T
	root, user, legacy string
	home, release      string
	old                Old
	said               []string
}

// newFixture is a user with an install under ~/.centurion: a database whose
// last row is only in its write-ahead log, settings that name the install,
// ctrn's state and the installed programs.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "lg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, root: root, user: filepath.Join(root, "u"), release: filepath.Join(root, "release")}
	f.legacy = filepath.Join(f.user, ".centurion")
	f.home = filepath.Join(f.user, ".legatus")
	f.old = Old{Path: f.legacy, Dir: f.legacy}
	t.Setenv("HOME", f.user)
	for _, v := range []string{"LEGATUS_HOME", "FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME", "CENTURION_DATABASE", "CENTURION_STORE"} {
		t.Setenv(v, "")
	}
	f.write("config.toml", "# mine\n[daemon]\nidle_exit = \"9m\"\ndatabase = \""+f.legacy+"/data/centurion.db\"\n"+
		"[anthropic]\nca_bundle = '"+f.legacy+"/ca.pem'\nnote = \""+f.legacy+"-other\"\nplugin = \""+f.legacy+"/share/centurion\"\n")
	f.write("ca.pem", "certificate")
	f.write("evals/one/out.json", "{}")
	f.write("ctrn.json", "{}")
	f.write("forma-projects.json", "{}")
	f.write("run/ctrn/x", "")
	f.write("tools/install.lock", "")
	f.write("versions/1/centurion/bin/centurion", services.Script("cli"))
	f.write("bin/centurion", services.Script("cli"))
	f.write("manifest.json", "{}")
	database(t, filepath.Join(f.legacy, "data", "centurion.db"))
	f.write("data/centurion.db.serve.lock", "")
	if err := os.Symlink(filepath.Join(f.legacy, "ca.pem"), filepath.Join(f.legacy, "data", "ca-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.release, 0o755); err != nil {
		t.Fatal(err)
	}
	fake.Write(t, f.release, "1", plat, fake.Standard("1"), []byte("lgs"))
	if err := os.WriteFile(filepath.Join(root, "self"), []byte("lgs"), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

// database writes a database in write-ahead mode that stays open, so its
// rows are in the log and not yet in the file.
func database(t *testing.T, path string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		"PRAGMA journal_mode=WAL", "PRAGMA wal_autocheckpoint=0",
		"CREATE TABLE t(v TEXT)", "CREATE INDEX i ON t(v)",
		"INSERT INTO t WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<500) SELECT 'row ' || x FROM n",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	if st, err := os.Stat(path + "-wal"); err != nil || st.Size() == 0 {
		t.Fatal("no write-ahead log", err)
	}
	return db
}

func rows(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM t").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *fixture) write(rel, content string) {
	f.t.Helper()
	p := filepath.Join(f.legacy, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) migration() *Import {
	return &Import{
		Old: f.old, Home: f.home, Copy: true, DefaultConfig: install.DefaultConfig,
		Say: func(format string, a ...any) { f.said = append(f.said, fmt.Sprintf(format, a...)) },
	}
}

func (f *fixture) install(imp install.Import) error {
	in := &install.Installer{
		Home: f.home, Platform: plat, Source: fetch.Dir{Path: f.release}, Self: filepath.Join(f.root, "self"), Import: imp,
	}
	_, err := in.Install(context.Background())
	return err
}

// snapshot is every path under dir with its mode and content.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || strings.HasSuffix(p, "-shm") {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s %s", p, info.Mode())
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, " %s", fake.Sum(data))
		}
		b.WriteByte('\n')
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func (f *fixture) nothingCopied() {
	f.t.Helper()
	for _, p := range []string{"centurion", RecordName, stagingName, asideName, "manifest.json", "current", "bin/lgs"} {
		if _, err := os.Lstat(filepath.Join(f.home, p)); err == nil {
			f.t.Errorf("%s was left in the new home", p)
		}
	}
}

func TestCopy(t *testing.T) {
	f := newFixture(t)
	before := snapshot(t, f.legacy)
	if err := f.install(f.migration()); err != nil {
		t.Fatal(err)
	}
	if got := snapshot(t, f.legacy); got != before {
		t.Fatalf("the old install changed:\n%s\n%s", before, got)
	}
	to := filepath.Join(f.home, "centurion")
	if n := rows(t, filepath.Join(to, "data", "centurion.db")); n != 500 {
		t.Fatal(n, "rows")
	}
	config, err := os.ReadFile(filepath.Join(to, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	want := "# mine\n[daemon]\nidle_exit = \"9m\"\ndatabase = \"" + to + "/data/centurion.db\"\n" +
		"[anthropic]\nca_bundle = '" + to + "/ca.pem'\nnote = \"" + f.legacy + "-other\"\nplugin = \"" + f.home + "/share/centurion\"\n"
	if string(config) != want {
		t.Fatalf("config.toml:\n%s", config)
	}
	if link, err := os.Readlink(filepath.Join(to, "data", "ca-link")); link != to+"/ca.pem" {
		t.Fatal(link, err)
	}
	for _, p := range []string{"ca.pem", "evals/one/out.json"} {
		if _, err := os.Stat(filepath.Join(to, p)); err != nil {
			t.Error(err)
		}
	}
	for _, p := range []string{"bin", "versions", "run", "tools", "manifest.json", "ctrn.json", "forma-projects.json", "data/centurion.db.serve.lock"} {
		if _, err := os.Lstat(filepath.Join(to, p)); err == nil {
			t.Errorf("%s was copied", p)
		}
	}
	said := strings.Join(f.said, "\n")
	for _, want := range []string{"ctrn.json (", "forma-projects.json (", "checked data/centurion.db", "you may delete it", "as the old programs: bin, versions, tools in "} {
		if !strings.Contains(said, want) {
			t.Errorf("did not say %q:\n%s", want, said)
		}
	}
	r, err := ReadRecord(f.home)
	if err != nil || r == nil || !r.Copied || r.From != f.legacy {
		t.Fatal(r, err)
	}
}

func TestAFailureAtEachStepLeavesBothSides(t *testing.T) {
	for _, name := range steps {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			before := snapshot(t, f.legacy)
			boom := errors.New("boom")
			step = func(s string) error {
				if s == name {
					return boom
				}
				return nil
			}
			t.Cleanup(func() { step = func(string) error { return nil } })
			if err := f.install(f.migration()); !errors.Is(err, boom) {
				t.Fatal(err)
			}
			if got := snapshot(t, f.legacy); got != before {
				t.Fatalf("the old install changed:\n%s", got)
			}
			f.nothingCopied()
			// And it can be run again.
			step = func(string) error { return nil }
			if err := f.install(f.migration()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestUndoPutsTheEmptyHomeAndRecordBack(t *testing.T) {
	f := newFixture(t)
	to := filepath.Join(f.home, "centurion")
	if err := os.MkdirAll(to, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(to, "config.toml"), []byte(install.DefaultConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, f.home)
	m := f.migration()
	if err := errors.Join(m.Stage(context.Background(), ""), m.Commit(), m.Undo()); err != nil {
		t.Fatal(err)
	}
	m.Close()
	if got := snapshot(t, f.home); got != before {
		t.Fatalf("%s\n%s", before, got)
	}
}

func TestDataInTheNewHomeIsNeverReplaced(t *testing.T) {
	f := newFixture(t)
	mine := filepath.Join(f.home, "centurion", "data", "centurion.db")
	if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("newer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.install(f.migration()); err == nil || !strings.Contains(err.Error(), "already holds data") {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(mine); string(data) != "newer" {
		t.Fatal(string(data), err)
	}
}

func TestAServiceThatWillNotStop(t *testing.T) {
	f := newFixture(t)
	f.write("fake.json", `{"Runs":["r1"]}`)
	daemon := services.Start(t, "daemon", nil, filepath.Join(f.legacy, "data", "centurion.db"))
	before := snapshot(t, f.legacy)
	err := f.install(f.migration())
	if err == nil || !strings.Contains(err.Error(), "unfinished run") {
		t.Fatal(err)
	}
	if got := snapshot(t, f.legacy); got != before {
		t.Fatalf("the old install changed:\n%s", got)
	}
	f.nothingCopied()

	// Idle, it is stopped by its own command and the copy goes on.
	f.write("fake.json", `{}`)
	if err := f.install(f.migration()); err != nil {
		t.Fatal(err)
	}
	if !services.Ended(daemon) {
		t.Fatal("the daemon still runs")
	}
}

func TestADaemonOfAnotherDatabaseInTheOldHome(t *testing.T) {
	f := newFixture(t)
	other := filepath.Join(f.legacy, "data", "other.db")
	services.Start(t, "daemon", nil, other)
	if err := f.install(f.migration()); err == nil || !strings.Contains(err.Error(), "still holds") {
		t.Fatal(err)
	} else if stop := "bin/centurion serve stop --database " + other; !strings.Contains(err.Error(), stop) {
		// The commands that answer its runs leave such a daemon running.
		t.Errorf("no %q in %v", stop, err)
	}
	f.nothingCopied()
}

func TestAStaleLockNamingALiveProcess(t *testing.T) {
	f := newFixture(t)
	// This test's own process ID, which must not be signalled.
	f.write("data/centurion.db.serve.lock", fmt.Sprint(os.Getpid()))
	if err := f.install(f.migration()); err != nil {
		t.Fatal(err)
	}
}

func TestADamagedDatabase(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, path string){
		"not a database": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("garbage"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a broken page": func(t *testing.T, path string) {
			db := database(t, path)
			if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
				t.Fatal(err)
			}
			db.Close()
			file, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if _, err := file.WriteAt([]byte(strings.Repeat("\xab", 4096)), 4096); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			damage(t, filepath.Join(f.legacy, "data", "second.db"))
			before := snapshot(t, f.legacy)
			err := f.install(f.migration())
			if err == nil || !strings.Contains(err.Error(), "second.db") {
				t.Fatal(err)
			}
			if got := snapshot(t, f.legacy); got != before {
				t.Fatalf("the old install changed:\n%s", got)
			}
			f.nothingCopied()
		})
	}
}

func TestTooLittleRoom(t *testing.T) {
	f := newFixture(t)
	real := freeBytes
	freeBytes = func(string) (uint64, error) { return 1 << 20, nil }
	t.Cleanup(func() { freeBytes = real })
	if err := f.install(f.migration()); err == nil || !strings.Contains(err.Error(), "not enough room") {
		t.Fatal(err)
	}
	f.nothingCopied()
}

func TestAChangeDuringTheCopyIsRefused(t *testing.T) {
	f := newFixture(t)
	step = func(s string) error {
		if s == "unchanged" {
			f.write("evals/two.json", "written while copying")
		}
		return nil
	}
	t.Cleanup(func() { step = func(string) error { return nil } })
	if err := f.install(f.migration()); err == nil || !strings.Contains(err.Error(), "changed while it was copied") {
		t.Fatal(err)
	}
	f.nothingCopied()
}

func TestTheLocksKeepADaemonOut(t *testing.T) {
	f := newFixture(t)
	lock := filepath.Join(f.legacy, "data", "centurion.db.serve.lock")
	tried := false
	step = func(s string) error {
		if s != "copy" {
			return nil
		}
		file, err := os.OpenFile(lock, os.O_RDWR, 0o600)
		if err != nil {
			return err
		}
		defer file.Close()
		tried = true
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("a daemon could start: %v", err)
		}
		return nil
	}
	t.Cleanup(func() { step = func(string) error { return nil } })
	if err := f.install(f.migration()); err != nil || !tried {
		t.Fatal(tried, err)
	}
}

func TestFind(t *testing.T) {
	f := newFixture(t)
	if old, err := Find(f.user, f.home); err != nil || old == nil || old.Dir != f.legacy {
		t.Fatal(old, err)
	}
	if _, err := Find(f.user, filepath.Join(f.legacy, "new")); err == nil {
		t.Fatal("a home inside the old install was accepted")
	}
	// A home around the old install does not hide it.
	if old, err := Find(f.user, f.user); err != nil || old == nil || old.Dir != f.legacy {
		t.Fatal(old, err)
	}
	// A home that is the old install, as after the old uninstall.
	if err := os.Remove(filepath.Join(f.legacy, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Find(f.user, f.legacy); err == nil || !strings.Contains(err.Error(), "choose another LEGATUS_HOME") {
		t.Fatal("a home that is the old install was accepted:", err)
	}
	// The link lgs suggests leads into the new home.
	if err := os.RemoveAll(f.legacy); err != nil {
		t.Fatal(err)
	}
	if old, err := Find(f.user, f.home); err != nil || old != nil {
		t.Fatal(old, err)
	}
	if err := os.MkdirAll(filepath.Join(f.home, "centurion", "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.home, "centurion"), f.legacy); err != nil {
		t.Fatal(err)
	}
	if old, err := Find(f.user, f.home); err != nil || old != nil {
		t.Fatal(old, err)
	}
}

// spelled is p with its part old written as as, which this disk reads as the
// same folder: another letter case, another Unicode form. A disk that tells
// them apart skips the test.
func spelled(t *testing.T, p, old, as string) string {
	t.Helper()
	other := strings.Replace(p, old, as, 1)
	at := other[:strings.Index(other, as)+len(as)]
	was := p[:len(at)-len(as)+len(old)]
	a, errA := os.Stat(at)
	b, errB := os.Stat(was)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		t.Skipf("this disk tells %s and %s apart", was, at)
	}
	return other
}

// A home inside the old install is refused however either path is written, as
// the import would copy the old install into itself.
func TestFindSeesAHomeInsideTheOldInstallUnderAnotherSpelling(t *testing.T) {
	for name, home := range map[string]func(*testing.T, *fixture) string{
		"another letter case": func(t *testing.T, f *fixture) string {
			return spelled(t, filepath.Join(f.legacy, "new", "home"), ".centurion", ".CENTURION")
		},
		"a link": func(t *testing.T, f *fixture) string {
			link := filepath.Join(f.root, "link")
			if err := os.Symlink(f.legacy, link); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(link, "new")
		},
		"another Unicode form": func(t *testing.T, f *fixture) string {
			named := filepath.Join(f.root, "caf\u00e9")
			if err := os.Rename(f.legacy, named); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(named, f.legacy); err != nil {
				t.Fatal(err)
			}
			return spelled(t, filepath.Join(named, "new"), "caf\u00e9", "cafe\u0301")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			p := home(t, f)
			if old, err := Find(f.user, p); err == nil || !strings.Contains(err.Error(), "is inside the old install") {
				t.Fatal(old, err)
			}
		})
	}
}

// What leads into an install under another spelling is seen as what it is.
func TestAnotherSpellingOfAnInstallIsNoWayAround(t *testing.T) {
	t.Run("a link to the Legatus home", func(t *testing.T) {
		f := newFixture(t)
		if err := os.MkdirAll(filepath.Join(f.home, "other"), 0o755); err != nil {
			t.Fatal(err)
		}
		to := spelled(t, filepath.Join(f.home, "other"), ".legatus", ".LEGATUS")
		if err := os.RemoveAll(filepath.Join(f.legacy, "data")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, filepath.Join(f.legacy, "data")); err != nil {
			t.Fatal(err)
		}
		if err := f.install(f.migration()); err == nil || !strings.Contains(err.Error(), "holds an install") {
			t.Fatal(err)
		}
		f.nothingCopied()
	})
	t.Run("the configured database", func(t *testing.T) {
		f := newFixture(t)
		db := spelled(t, filepath.Join(f.legacy, "data", "centurion.db"), ".centurion", ".CENTURION")
		f.write("config.toml", "[daemon]\ndatabase = \""+db+"\"\n")
		if err := f.install(f.migration()); err == nil || !strings.Contains(err.Error(), "by another path") {
			t.Fatal(err)
		}
		f.nothingCopied()
	})
	t.Run("an exported old home", func(t *testing.T) {
		f := newFixture(t)
		t.Setenv("CENTURION_HOME", spelled(t, f.legacy, ".centurion", ".CENTURION"))
		if err := f.install(f.migration()); err != nil {
			t.Fatal(err)
		}
		if said := strings.Join(f.said, "\n"); strings.Contains(said, "you may delete it") {
			t.Fatal(said)
		}
	})
}

// What is moved is backed up and brought up to date by the move itself, so that
// its runs can be listed when it says installed.
func TestTheMoveBringsTheCopiedDatabaseUpToDate(t *testing.T) {
	for _, used := range []string{"0", "unknown"} {
		t.Run(used, func(t *testing.T) {
			f := newFixture(t)
			t.Setenv("FAKE_UNRECORDED", used)
			old := snapshot(t, f.legacy)
			said, err := f.installed(f.migration())
			if err != nil {
				t.Fatal(err)
			}
			to := filepath.Join(f.home, "centurion")
			migrated, err := os.ReadFile(filepath.Join(to, "migrated"))
			if err != nil || !strings.Contains(string(migrated), "database="+to+"/data/centurion.db") {
				t.Fatal("not brought up to date:", string(migrated), err, said)
			}
			if !strings.Contains(said, "backed up Centurion's database") || strings.Contains(said, "Centurion unknown") {
				t.Error(said)
			}
			if snapshot(t, f.legacy) != old {
				t.Error("the old install changed")
			}
		})
	}
	t.Run("it cannot be opened", func(t *testing.T) {
		f := newFixture(t)
		t.Setenv("FAKE_UNRECORDED", "0")
		t.Setenv("FAKE_DB_FAIL", "migrate")
		said, err := f.installed(f.migration())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(said, "lgs update") || strings.Contains(said, "release before") {
			t.Error(said)
		}
	})
	t.Run("it cannot be backed up", func(t *testing.T) {
		f := newFixture(t)
		t.Setenv("FAKE_UNRECORDED", "0")
		t.Setenv("FAKE_DB_FAIL", "backup")
		said, err := f.installed(f.migration())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(said, "not brought up to date") || !strings.Contains(said, "'lgs update'") || strings.Contains(said, "nothing was changed") {
			t.Error(said)
		}
	})
}

// The move names the command that brings each of ctrn's Forma projects along.
func TestTheMoveSaysHowToBringTheFormaProjects(t *testing.T) {
	f := newFixture(t)
	f.write("forma-projects.json", `{"default":"app","projects":{"shop":"/srv/my shop","app":"/srv/app","bad":"/srv/a\u001b[2J","web":"/srv/.Grün web"}}`)
	said, err := f.installed(f.migration())
	if err != nil {
		t.Fatal(err)
	}
	// Forma takes no repository name with a space or such, so one is given.
	app := strings.Index(said, "lgs forma project new --name app --as app /srv/app")
	shop := strings.Index(said, "lgs forma project new --name shop --as my-shop '/srv/my shop'")
	if !strings.Contains(said, "--name web --as Gr-n-web '/srv/.Grün web'") {
		t.Error(said)
	}
	if app < 0 || shop < app {
		t.Error(said)
	}
	if strings.Contains(said, "\x1b") {
		t.Errorf("%q", said)
	}
}

// installed installs with imp and returns everything that was said.
func (f *fixture) installed(imp *Import) (string, error) {
	in := &install.Installer{
		Home: f.home, Platform: plat, Source: fetch.Dir{Path: f.release}, Self: filepath.Join(f.root, "self"), Import: imp,
		Log: func(format string, a ...any) { f.said = append(f.said, fmt.Sprintf(format, a...)) },
	}
	res, err := in.Install(context.Background())
	return strings.Join(append(f.said, res.Closing...), "\n"), err
}

// The old folder is not said to be free to delete while the new install still
// leads into it: by a link that was kept, or by a setting that names it in
// another spelling.
func TestTheOldFolderIsKeptWhileSomethingStillLeadsIntoIt(t *testing.T) {
	const free = "you may delete it"
	t.Run("a kept link", func(t *testing.T) {
		f := newFixture(t)
		to := spelled(t, filepath.Join(f.legacy, "ca.pem"), ".centurion", ".CENTURION")
		if err := os.Symlink(to, filepath.Join(f.legacy, "other-ca")); err != nil {
			t.Fatal(err)
		}
		said, err := f.installed(f.migration())
		if err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(f.home, "centurion", "other-ca")
		if strings.Contains(said, free) || !strings.Contains(said, "do not delete the old folder") || !strings.Contains(said, link+" -> "+to) {
			t.Error(said)
		}
	})
	t.Run("a path in config.toml", func(t *testing.T) {
		f := newFixture(t)
		to := spelled(t, filepath.Join(f.legacy, "ca.pem"), ".centurion", ".CENTURION")
		f.write("config.toml", "[anthropic]\nca_bundle = '"+to+"' # mine\n")
		said, err := f.installed(f.migration())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(said, free) || !strings.Contains(said, "do not delete the old folder") || !strings.Contains(said, to) {
			t.Error(said)
		}
	})
	t.Run("a link that leads elsewhere", func(t *testing.T) {
		f := newFixture(t)
		f.linkOut("evals/one/out.json", "elsewhere.json", false)
		said, err := f.installed(f.migration())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(said, free) {
			t.Error(said)
		}
	})
}

// linkOut moves a path of the old install to outside it and links to it.
func (f *fixture) linkOut(rel, to string, relative bool) string {
	f.t.Helper()
	from, out := filepath.Join(f.legacy, rel), filepath.Join(f.user, to)
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Rename(from, out); err != nil {
		f.t.Fatal(err)
	}
	text := out
	if relative {
		var err error
		if text, err = filepath.Rel(filepath.Dir(from), out); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := os.Symlink(text, from); err != nil {
		f.t.Fatal(err)
	}
	return out
}

// plain fails unless rel of the new Centurion home is there and is no link.
func (f *fixture) plain(rel string) string {
	f.t.Helper()
	p := filepath.Join(f.home, "centurion", rel)
	if st, err := os.Lstat(p); err != nil || st.Mode()&fs.ModeSymlink != 0 {
		f.t.Fatal(rel, " is missing or is a link ", err)
	}
	return p
}

func TestLinksOutOfTheOldInstallAreCopied(t *testing.T) {
	for _, relative := range []bool{false, true} {
		for name, link := range map[string]struct{ rel, to string }{
			"config.toml": {"config.toml", "dotfiles/centurion.toml"},
			"data":        {"data", "cdata"},
			"a database":  {"data/centurion.db", "dbs/real.db"},
		} {
			t.Run(fmt.Sprintf("%s relative=%v", name, relative), func(t *testing.T) {
				f := newFixture(t)
				if link.rel == "data/centurion.db" {
					// The write-ahead log stays beside the database it belongs to.
					for _, suffix := range []string{"-wal", "-shm"} {
						f.linkOut(link.rel+suffix, link.to+suffix, false)
						if err := os.Remove(filepath.Join(f.legacy, link.rel+suffix)); err != nil {
							t.Fatal(err)
						}
					}
				}
				out := f.linkOut(link.rel, link.to, relative)
				before, theirs := snapshot(t, f.legacy), snapshot(t, out)
				if err := f.install(f.migration()); err != nil {
					t.Fatal(err)
				}
				if snapshot(t, f.legacy) != before || snapshot(t, out) != theirs {
					t.Fatal("the old install or what it links to changed")
				}
				f.plain(link.rel)
				config, err := os.ReadFile(f.plain("config.toml"))
				if err != nil || !strings.Contains(string(config), "idle_exit = \"9m\"") {
					t.Fatal(string(config), err)
				}
				f.plain("data")
				if n := rows(t, f.plain("data/centurion.db")); n != 500 {
					t.Fatal(n, "rows")
				}
				if !strings.Contains(strings.Join(f.said, "\n"), "checked data/centurion.db") {
					t.Fatal(f.said)
				}
			})
		}
	}
}

func TestADamagedDatabaseBehindALink(t *testing.T) {
	f := newFixture(t)
	f.write("data/second.db", "garbage")
	f.linkOut("data", "cdata", true)
	if err := f.install(f.migration()); err == nil || !strings.Contains(err.Error(), "second.db") {
		t.Fatal(err)
	}
	f.nothingCopied()
}

func TestALinkThatCannotBeCopiedIsRefused(t *testing.T) {
	for name, tc := range map[string]struct{ rel, to, want string }{
		"settings that are not there": {"config.toml", "gone.toml", "cannot be read"},
		"data that is not there":      {"data", "gone", "cannot be read"},
		"data that holds the install": {"data", "..", "holds an install"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			p := filepath.Join(f.legacy, tc.rel)
			if err := os.RemoveAll(p); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(f.legacy, "..", tc.to), p); err != nil {
				t.Fatal(err)
			}
			err := f.install(f.migration())
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), p) {
				t.Fatal(err)
			}
			f.nothingCopied()
		})
	}
}

func TestOtherLinksAreKeptAndNamed(t *testing.T) {
	f := newFixture(t)
	f.linkOut("evals/one/out.json", "elsewhere.json", true)
	if err := os.Symlink("nowhere", filepath.Join(f.legacy, "dangling")); err != nil {
		t.Fatal(err)
	}
	if err := f.install(f.migration()); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(f.home, "centurion", "evals", "one", "out.json")
	if data, err := os.ReadFile(p); err != nil || string(data) != "{}" {
		t.Fatal(string(data), err)
	}
	said := strings.Join(f.said, "\n")
	for _, want := range []string{"kept as a link out of the old install", "dangling (a link to nothing)"} {
		if !strings.Contains(said, want) {
			t.Errorf("did not say %q:\n%s", want, said)
		}
	}
}

func TestLinksIntoLinkedDataFollowTheCopy(t *testing.T) {
	f := newFixture(t)
	f.write("data/notes.txt", "notes")
	for name, to := range map[string]string{"abs": filepath.Join(f.legacy, "data", "notes.txt"), "rel": "data/notes.txt"} {
		if err := os.Symlink(to, filepath.Join(f.legacy, name)); err != nil {
			t.Fatal(err)
		}
	}
	f.linkOut("data", "cdata", true)
	if err := f.install(f.migration()); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(f.home, "centurion")
	for name, want := range map[string]string{"abs": to + "/data/notes.txt", "rel": "data/notes.txt"} {
		if got, err := os.Readlink(filepath.Join(to, name)); got != want {
			t.Errorf("%s -> %s, %v; want %s", name, got, err, want)
		}
	}
}

func TestAnExportedOldHomeIsNotOfferedForDeletion(t *testing.T) {
	f := newFixture(t)
	t.Setenv("CENTURION_HOME", f.legacy)
	if err := f.install(f.migration()); err != nil {
		t.Fatal(err)
	}
	said := strings.Join(f.said, "\n")
	if strings.Contains(said, "you may delete it") || !strings.Contains(said, "do not delete the old folder: CENTURION_HOME") {
		t.Fatal(said)
	}
}

func TestADatabaseOutsideTheOldInstall(t *testing.T) {
	t.Run("an absolute path is named", func(t *testing.T) {
		f := newFixture(t)
		other := filepath.Join(f.user, "elsewhere", "engine.db")
		f.write("config.toml", "[daemon]\ndatabase = \""+other+"\"\n")
		if err := f.install(f.migration()); err != nil {
			t.Fatal(err)
		}
		if said := strings.Join(f.said, "\n"); !strings.Contains(said, "the database "+other+" is outside") {
			t.Fatal(said)
		}
	})
	t.Run("a relative path out is refused", func(t *testing.T) {
		f := newFixture(t)
		f.write("config.toml", "[daemon]\ndatabase = \"../elsewhere/engine.db\"\n")
		if err := f.install(f.migration()); err == nil || !strings.Contains(err.Error(), "absolute path") {
			t.Fatal(err)
		}
		f.nothingCopied()
	})
}

// TestKilledRunHelper is the run that TestAnImportKilledAtEachStepIsFinished
// ends in the middle: it is this test binary, run again.
func TestKilledRunHelper(t *testing.T) {
	at := os.Getenv("LGS_TEST_EXIT_AT")
	if at == "" {
		t.Skip("run by another test")
	}
	step = func(s string) error {
		if s == at {
			os.Exit(99)
		}
		return nil
	}
	root := os.Getenv("LGS_TEST_ROOT")
	legacy := filepath.Join(root, "u", ".centurion")
	f := &fixture{t: t, root: root, home: filepath.Join(root, "u", ".legatus"),
		release: filepath.Join(root, "release"), old: Old{Path: legacy, Dir: legacy}}
	t.Fatalf("not ended at %s: %v", at, f.install(f.migration()))
}

// What lgs does on the next run: it imports only when the record says nothing
// was copied.
func TestAnImportKilledAtEachStepIsFinished(t *testing.T) {
	for _, at := range steps {
		t.Run(at, func(t *testing.T) {
			f := newFixture(t)
			before := snapshot(t, f.legacy)
			cmd := exec.Command(os.Args[0], "-test.run=^TestKilledRunHelper$")
			cmd.Env = append(os.Environ(), "LGS_TEST_EXIT_AT="+at, "LGS_TEST_ROOT="+f.root, "TMPDIR="+t.TempDir())
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 99 {
				t.Fatalf("%v\n%s", err, out)
			}
			record, err := ReadRecord(f.home)
			if err != nil {
				t.Fatal(err)
			}
			var imp install.Import
			if record == nil || !record.Copied {
				if at == "placed" {
					t.Fatal("a placed copy was not recognised")
				}
				imp = f.migration()
			} else if at != "placed" {
				t.Fatal("a copy that was not placed counts")
			}
			if err := f.install(imp); err != nil {
				t.Fatal(err)
			}
			if record, err = ReadRecord(f.home); err != nil || record == nil || !record.Copied {
				t.Fatal(record, err)
			}
			if n := rows(t, filepath.Join(f.home, "centurion", "data", "centurion.db")); n != 500 {
				t.Fatal(n, "rows")
			}
			if data, err := os.ReadFile(filepath.Join(f.home, "share", "centurion", "plugin.json")); string(data) != "plugin-1" {
				t.Fatal(string(data), err)
			}
			if snapshot(t, f.legacy) != before {
				t.Fatal("the old install changed")
			}
		})
	}
}

// A moved install keeps the person's folders and comments; only the tables of
// the release are added.
func TestCopyKeepsThePersonsWorkflowFolders(t *testing.T) {
	f := newFixture(t)
	theirs := "# mine\n[daemon]\nidle_exit = \"9m\"\n\n[workflow_folder.\"acme\"]\npath = \"/opt/acme\" # keep\n"
	f.write("config.toml", theirs)
	fake.Write(t, f.release, "1", plat, fake.WithWorkflows(fake.Standard("1"), "legatus"), []byte("lgs"))
	if err := f.install(f.migration()); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join(f.home, "centurion", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	// The release's tables: its workflows, after theirs, and what they may be
	// granted, two tables to each workflow lgs starts.
	want, err := folders.Set(theirs, folders.WorkflowFolder, folders.Label("legatus"), folders.Path(f.home, "legatus"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(config), want) || len(folders.Grants(string(config))) != 2*len(fake.Own) {
		t.Fatalf("config.toml:\n%s\nwant it to start:\n%s", config, want)
	}
}

func TestTheMoveIsRefusedWhileRunsAreUnfinished(t *testing.T) {
	f := newFixture(t)
	f.write("fake.json", `{"Runs":["run-a","run-b"]}`)
	before := snapshot(t, f.legacy)
	err := f.install(f.migration())
	if err == nil {
		t.Fatal("the move went on")
	}
	cli := "env CENTURION_HOME=" + f.legacy + " " + f.legacy + "/bin/centurion"
	for _, want := range []string{"2 unfinished run(s)", "nothing was copied", "run-a (waiting_user)", "run-b (waiting_user)",
		cli + " gate list run-a", cli + " gate approve run-a", cli + " run cancel run-b"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in:\n%s", want, err)
		}
	}
	if got := snapshot(t, f.legacy); got != before {
		t.Fatalf("the old install changed:\n%s\n%s", before, got)
	}
	f.nothingCopied()
}

func TestTheMoveIsRefusedWhenTheRunsCannotBeRead(t *testing.T) {
	for name, damage := range map[string]func(f *fixture){
		"run list fails": func(f *fixture) { f.write("fake.json", `{"ListRefused":true}`) },
		"no centurion": func(f *fixture) {
			for _, p := range []string{"bin/centurion", "versions/1/centurion/bin/centurion"} {
				if err := os.Remove(filepath.Join(f.legacy, p)); err != nil {
					f.t.Fatal(err)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			damage(f)
			err := f.install(f.migration())
			if err == nil || !strings.Contains(err.Error(), "cannot tell whether") || !strings.Contains(err.Error(), "nothing was copied") {
				t.Fatal(err)
			}
			f.nothingCopied()
		})
	}
}

// markRun puts into a database what the fake centurion lists as a run of it.
func markRun(t *testing.T, path, id, status string) {
	t.Helper()
	if _, err := database(t, path).Exec("CREATE TABLE marked(v TEXT); INSERT INTO marked VALUES ('fake-run:" + id + ":" + status + ";')"); err != nil {
		t.Fatal(err)
	}
}

func TestEveryCopiedDatabaseIsAsked(t *testing.T) {
	f := newFixture(t)
	second := filepath.Join(f.legacy, "data", "second.db")
	markRun(t, second, "run-s", "waiting_signal")
	err := f.install(f.migration())
	if err == nil {
		t.Fatal("the move went on")
	}
	old := "env CENTURION_HOME=" + f.legacy + " " + f.legacy + "/bin/centurion --database " + second
	for _, want := range []string{"1 unfinished run(s)", "run-s (waiting_signal)", old + " run show run-s", old + " run cancel run-s"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in:\n%s", want, err)
		}
	}
	// Only a run that waits for a person has a gate to answer.
	if strings.Contains(err.Error(), "gate approve") {
		t.Error(err)
	}
	f.nothingCopied()
}

// centurion writes its tables into any database it is asked about, so it is
// asked about a copy that is then thrown away.
func TestAskingForRunsLeavesTheCopiedDatabasesAsTheyWere(t *testing.T) {
	f := newFixture(t)
	other := filepath.Join(f.legacy, "data", "other.sqlite")
	database(t, other)
	if err := f.install(f.migration()); err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(filepath.Join(f.home, "centurion", "data", "other.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(copied), "asked") {
		t.Fatal("the copy was written to")
	}
	left, _ := filepath.Glob(filepath.Join(f.home, "centurion", "ask*"))
	if len(left) > 0 {
		t.Fatal(left)
	}
}

func TestADatabaseOutsideTheOldInstallIsNotAsked(t *testing.T) {
	f := newFixture(t)
	other := filepath.Join(f.user, "elsewhere", "engine.db")
	markRun(t, other, "run-o", "waiting_user")
	f.write("config.toml", "[daemon]\ndatabase = \""+other+"\"\n")
	if err := f.install(f.migration()); err != nil {
		t.Fatal(err)
	}
}

func TestTheRefusalWithARunningDaemonNamesTheRuns(t *testing.T) {
	f := newFixture(t)
	f.write("fake.json", `{"Runs":["run-a","run-b"]}`)
	services.Start(t, "daemon", nil, filepath.Join(f.legacy, "data", "centurion.db"))
	err := f.install(f.migration())
	if err == nil {
		t.Fatal("the move went on")
	}
	cli := "env CENTURION_HOME=" + f.legacy + " " + f.legacy + "/bin/centurion"
	for _, want := range []string{"2 unfinished run(s)", "nothing was copied", cli + " run cancel run-a", cli + " run cancel run-b"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in:\n%s", want, err)
		}
	}
	f.nothingCopied()
}

func TestAnExportedDatabaseOfTheOldInstallIsRefused(t *testing.T) {
	f := newFixture(t)
	t.Setenv("CENTURION_DATABASE", filepath.Join(f.legacy, "data", "centurion.db"))
	err := f.install(f.migration())
	if err == nil || !strings.Contains(err.Error(), "unset CENTURION_DATABASE") {
		t.Fatal(err)
	}
	f.nothingCopied()
}

// A run cut off once the copy is in place never says its last words, so the
// next one says them, once.
func TestTheLastWordsOfACutCopyAreSaidLater(t *testing.T) {
	f := newFixture(t)
	f.write("forma-projects.json", `{"projects":{"app":"/src/app"}}`)
	m := f.migration()
	t.Cleanup(m.Close)
	if err := os.MkdirAll(f.home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Stage(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Commit(); err != nil {
		t.Fatal(err)
	}
	tell := func() string {
		f.said = nil
		say := f.migration().Say
		if err := Tell(f.old, f.home, say); err != nil {
			t.Fatal(err)
		}
		return strings.Join(f.said, "\n")
	}
	said := tell()
	for _, want := range []string{"lgs forma project new --name app --as app /src/app", "you may delete it"} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in:\n%s", want, said)
		}
	}
	if again := tell(); again != "" {
		t.Error(again)
	}
}

// With a release whose Centurion can join a moved store, that Centurion says
// which runs are unfinished, of every principal, and the old one is not needed.
func TestTheNewCenturionSaysWhichRunsAreUnfinished(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "1")
	f := newFixture(t)
	second := filepath.Join(f.legacy, "data", "second.db")
	database(t, second)
	f.write("data/second.db.unfinished", `[{"id":"run-s","state":"waiting_user","principal":"alice","workflow":"build"}]`)
	before := snapshot(t, f.legacy)
	err := f.install(f.migration())
	if err == nil {
		t.Fatal("the move went on")
	}
	old := "env CENTURION_HOME=" + f.legacy + " " + f.legacy + "/bin/centurion --principal alice --database " + second
	// Only what works for another principal is printed, and why.
	for _, want := range []string{"1 unfinished run(s)", "nothing was copied", "run-s (waiting_user)", old + " gate list run-s", old + " run cancel run-s",
		old + " interaction list", "cannot tell whether it maps alice to one"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in:\n%s", want, err)
		}
	}
	if strings.Contains(err.Error(), old+" gate approve") || strings.Contains(err.Error(), "gate reject run-s") {
		t.Error(err)
	}
	if got := snapshot(t, f.legacy); got != before {
		t.Fatalf("the old install changed:\n%s\n%s", before, got)
	}
	f.nothingCopied()

	// Without the old program the commands cannot be run, and the way out is said.
	for _, p := range []string{"bin/centurion", "versions/1/centurion/bin/centurion"} {
		if err := os.Remove(filepath.Join(f.legacy, p)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.install(f.migration()); err == nil || !strings.Contains(err.Error(), "--fresh") {
		t.Fatal(err)
	}
	f.nothingCopied()
}

func TestAMoveWithoutTheOldCenturionJoinsTheStore(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "1")
	f := newFixture(t)
	// The database is of an older Centurion, so it is backed up and brought up
	// to date once its store is joined.
	t.Setenv("FAKE_UNRECORDED", "0")
	old := filepath.Join(f.legacy, "data", "centurion.db")
	f.write("data/centurion.db.remembered", old+"\n")
	for _, p := range []string{"bin/centurion", "versions/1/centurion/bin/centurion"} {
		if err := os.Remove(filepath.Join(f.legacy, p)); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshot(t, f.legacy)
	said, err := f.installed(f.migration())
	if err != nil {
		t.Fatal(err, said)
	}
	db := filepath.Join(f.home, "centurion", "data", "centurion.db")
	got, err := os.ReadFile(db + ".remembered")
	if err != nil || strings.TrimSpace(string(got)) != db {
		t.Fatalf("the store belongs to %s (%v)\n%s", got, err, said)
	}
	order, err := os.ReadFile(filepath.Join(f.home, "centurion", "order"))
	if err != nil || !strings.HasPrefix(string(order), "rejoin "+db+"\nbackup\nmigrate\n") {
		t.Fatalf("%q (%v)\n%s", order, err, said)
	}
	if got := snapshot(t, f.legacy); got != before {
		t.Fatalf("the old install changed:\n%s\n%s", before, got)
	}
}

func TestARefusedCheckStopsTheMove(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "1")
	f := newFixture(t)
	f.write("data/centurion.db.remembered", filepath.Join(f.legacy, "data", "centurion.db")+"\n")
	f.write("data/centurion.db.refuse", "unrelated\n")
	if err := f.install(f.migration()); err == nil || !strings.Contains(err.Error(), "the fake refuses: unrelated") {
		t.Fatal(err)
	}
	f.nothingCopied()
}

// A run left open in a backup, or in the database of an eval, cannot sensibly
// be finished: those are named and never refuse the move.
func TestBackupsAndEvalDatabasesNeverRefuseTheMove(t *testing.T) {
	const (
		backup = "data/backups/centurion.db/000001/engine.db"
		eval   = "evals/20260101T000000Z/01-greet/centurion.db"
	)
	setUp := func(t *testing.T, joins bool) *fixture {
		f := newFixture(t)
		if joins {
			t.Setenv("FAKE_REJOIN", "1")
		}
		for _, rel := range []string{backup, eval} {
			markRun(t, filepath.Join(f.legacy, rel), "run-x", "waiting_user")
			f.write(rel+".unfinished", `[{"id":"run-x","state":"waiting_user","principal":"local"}]`)
			f.write(rel+".remembered", filepath.Join(f.legacy, rel)+"\n")
		}
		f.write("data/backups/centurion.db/000001/copy.json", "{}")
		f.write("evals/20260101T000000Z/01-greet/bundles/eval/eval_file.lua", "")
		f.write("evals/20260101T000000Z/01-greet/bundles/eval/main.lua", "return require(\"centurion.eval\").run()\n")
		return f
	}
	for name, joins := range map[string]bool{"asked by the new Centurion": true, "asked by the old one": false} {
		t.Run(name, func(t *testing.T) {
			f := setUp(t, joins)
			said, err := f.installed(f.migration())
			if err != nil {
				t.Fatal(err)
			}
			var line string
			for _, l := range f.said {
				if strings.Contains(l, "unfinished runs") {
					line = l
				}
			}
			if !strings.Contains(line, backup) || !strings.Contains(line, eval) || strings.Contains(line, "\n") {
				t.Fatalf("%q\n%s", line, said)
			}
			// Neither is joined: a backup stays as it was made.
			for _, rel := range []string{backup, eval} {
				got, err := os.ReadFile(filepath.Join(f.home, "centurion", rel+".remembered"))
				if err != nil || strings.TrimSpace(string(got)) != filepath.Join(f.legacy, rel) {
					t.Errorf("%s was joined: %s %v", rel, got, err)
				}
			}
		})
	}
	// What cannot be told from a database in use refuses.
	for name, missing := range map[string]string{
		"a backups folder without its description": "data/backups/centurion.db/000001/copy.json",
		"a folder that lacks the eval's workflow":  "evals/20260101T000000Z/01-greet/bundles/eval/eval_file.lua",
	} {
		t.Run(name, func(t *testing.T) {
			f := setUp(t, true)
			if err := os.Remove(filepath.Join(f.legacy, missing)); err != nil {
				t.Fatal(err)
			}
			if err := f.install(f.migration()); err == nil || !strings.Contains(err.Error(), "1 unfinished run(s)") {
				t.Fatal(err)
			}
			f.nothingCopied()
		})
	}
}

func TestAFileThatIsNoEngineDatabaseIsSkipped(t *testing.T) {
	t.Setenv("FAKE_REJOIN", "1")
	f := newFixture(t)
	database(t, filepath.Join(f.legacy, "data", "other.db"))
	f.write("data/other.db.notengine", "")
	if err := f.install(f.migration()); err != nil {
		t.Fatal(err)
	}
}

// A store that is not beside its database is not copied, and new programs
// would go on writing to it.
func TestAStoreNamedByTheEnvironmentRefusesTheMove(t *testing.T) {
	f := newFixture(t)
	store := filepath.Join(f.root, "elsewhere", "kept.db")
	t.Setenv("CENTURION_STORE", store)
	err := f.install(f.migration())
	beside := filepath.Join(f.legacy, "data", "centurion-store.db")
	if err == nil || !strings.Contains(err.Error(), store) || !strings.Contains(err.Error(), beside) ||
		!strings.Contains(err.Error(), "unset CENTURION_STORE") {
		t.Fatal(err)
	}
	// A write-ahead log left beside the place it is copied to would damage it.
	for _, want := range []string{"first move away " + beside + ", " + beside + "-wal and " + beside + "-shm",
		"with its -wal and -shm files"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in:\n%s", want, err)
		}
	}
	f.nothingCopied()
}

// The commands for the old install name its own program, also where that is
// the release's and not bin's, and say to use no other.
func TestTheRefusalNamesTheOldInstallsOwnProgram(t *testing.T) {
	f := newFixture(t)
	m := f.migration()
	m.Old = f.old
	f.write("current/centurion/bin/centurion", "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(f.legacy, "current", "centurion", "bin", "centurion"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.legacy, "bin", "centurion")); err != nil {
		t.Fatal(err)
	}
	said := m.refusal([]oldRun{{Run: service.Run{ID: "run-a", Status: "pending"}}}).Error()
	for _, want := range []string{f.legacy + "/current/centurion/bin/centurion run cancel run-a",
		"Do not use the new centurion on " + f.legacy} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in:\n%s", want, said)
		}
	}
}

// With LGS_E2E_FORMA, the printed line is run as printed, on a folder that
// Forma takes no name from.
func TestTheFormaLineWorksForAFolderWithASpace(t *testing.T) {
	forma := os.Getenv("LGS_E2E_FORMA")
	if forma == "" {
		t.Skip("set LGS_E2E_FORMA")
	}
	f := newFixture(t)
	dir := filepath.Join(f.root, "my app")
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	list, err := json.Marshal(map[string]any{"projects": map[string]string{"app": dir}})
	if err != nil {
		t.Fatal(err)
	}
	f.write("forma-projects.json", string(list))
	said, err := f.installed(f.migration())
	if err != nil {
		t.Fatal(err)
	}
	_, line, found := strings.Cut(said, "lgs forma ")
	if !found {
		t.Fatal(said)
	}
	line, _, _ = strings.Cut(line, "\n")
	cmd := exec.Command("/bin/sh", "-c", `"$FORMA" `+line)
	cmd.Env = append(os.Environ(), "FORMA="+forma, "FORMA_HOME="+filepath.Join(f.root, "forma-home"),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(line, string(out))
	}
}
