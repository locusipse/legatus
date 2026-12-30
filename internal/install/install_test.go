package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	fake "github.com/locusipse/legatus/internal/fakerelease"
	"github.com/locusipse/legatus/internal/fetch"
	"github.com/locusipse/legatus/internal/manifest"
)

const plat = "testos-testarch"

// program stands in for the lgs that is running and released.
const program = "program v1"

type fixture struct {
	home, self string
	said       *[]string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	for _, v := range []string{"LEGATUS_HOME", "FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME", "CENTURION_DATABASE", "FAKE_EXIT"} {
		t.Setenv(v, "")
	}
	self := filepath.Join(root, "self")
	write(t, self, program)
	return fixture{home: filepath.Join(root, "home"), self: self, said: &[]string{}}
}

func (f fixture) installer(dir string) *Installer {
	return &Installer{
		Home: f.home, Platform: plat, Source: fetch.Dir{Path: dir}, Self: f.self,
		Log: func(format string, a ...any) { *f.said = append(*f.said, fmt.Sprintf(format, a...)) },
	}
}

func (f fixture) path(p string) string { return filepath.Join(f.home, filepath.FromSlash(p)) }

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func releaseDir(t *testing.T, rel string, comps fake.Components) string {
	t.Helper()
	return fake.Write(t, t.TempDir(), rel, plat, comps, []byte(program))
}

// install installs a fresh fake release and fails the test on an error.
func (f fixture) install(t *testing.T, rel string, comps fake.Components) {
	t.Helper()
	if _, err := f.installer(releaseDir(t, rel, comps)).Install(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// snapshot is everything in the home but the lock.
func (f fixture) snapshot(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(f.home, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() == ".lock" {
			return err
		}
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(f.home, p)
		switch {
		case st.Mode()&fs.ModeSymlink != 0:
			l, _ := os.Readlink(p)
			fmt.Fprintf(&b, "%s -> %s\n", rel, l)
		case st.IsDir():
			fmt.Fprintf(&b, "%s/\n", rel)
		default:
			body, _ := os.ReadFile(p)
			fmt.Fprintf(&b, "%s %v %s\n", rel, st.Mode().Perm(), fake.Sum(body))
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return b.String()
}

func (f fixture) unchanged(t *testing.T, before string) {
	t.Helper()
	if after := f.snapshot(t); after != before {
		t.Fatalf("changed:\n%s\nwas:\n%s", after, before)
	}
}

func wantError(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Fatalf("got %v, want an error with %q", err, text)
	}
}

func afterSwitchFails(t *testing.T) { switchFailsAt(t, "shares") }

func switchFailsAt(t *testing.T, step string) {
	old := reached
	reached = func(s string) error {
		if s == step {
			return errors.New("disk full")
		}
		return nil
	}
	t.Cleanup(func() { reached = old })
}

func TestInstallLaysOutTheHome(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	m, err := manifest.Read(f.home)
	if err != nil || m.Release != "1" || m.FormaExplorer != "1" || m.ProgramSHA256 != fake.Sum([]byte(program)) {
		t.Fatalf("%+v %v", m, err)
	}
	for _, p := range []string{"bin/lgs", "bin/forma", "bin/planar", "bin/centurion", "bin/centuriond",
		"bin/centurion-explorer", "bin/planar-explorer", "forma", "planar", "centurion/data", "centurion/config.toml",
		"share/centurion/plugin.json", "current/forma/bin/forma"} {
		if !exists(f.path(p)) {
			t.Errorf("%s is missing", p)
		}
	}
	if got := read(t, f.path("centurion/config.toml")); got != DefaultConfig || strings.Contains(got, "workflow") {
		t.Errorf("config.toml:\n%s", got)
	}
}

// The launcher in an Explorer archive may set no store.
func TestExplorerGetsCenturionsStore(t *testing.T) {
	f := newFixture(t)
	c := fake.Standard("1")
	c["centurion-explorer"]["bin/centurion-explorer"] = "#!/bin/sh\necho \"store=$EXPLORER_CENTURION_STORE\"\n"
	f.install(t, "1", c)
	home := f.path("centurion")
	for _, tc := range []struct {
		name, config string
		env          []string
		want         string
	}{
		{"as installed", DefaultConfig, nil, home + "/data/centurion-store.db"},
		{"no database named", "", nil, home + "/data/centurion-store.db"},
		{"a relative database", "[daemon]\ndatabase = \"d/x.db\" # c\n[x]\ndatabase = \"no\"\n", nil, home + "/d/x-store.db"},
		{"an absolute database", "[daemon]\ndatabase = \"/abs/y.sqlite\"\n", nil, "/abs/y-store.db"},
		{"CENTURION_DATABASE", DefaultConfig, []string{"CENTURION_DATABASE=/env/z.db"}, "/env/z-store.db"},
		{"Explorer's database", DefaultConfig, []string{"EXPLORER_CENTURION_DATABASE=/mine.db"}, "/mine-store.db"},
		{"CENTURION_STORE", DefaultConfig, []string{"CENTURION_STORE=/s.db"}, "/s.db"},
		{"a value set already", DefaultConfig, []string{"EXPLORER_CENTURION_STORE=/kept.db"}, "/kept.db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(t, f.path("centurion/config.toml"), tc.config)
			cmd := exec.Command(f.path("bin/centurion-explorer"))
			cmd.Env = append(os.Environ(), append([]string{"CENTURION_DATABASE=", "CENTURION_STORE=",
				"EXPLORER_CENTURION_DATABASE=", "EXPLORER_CENTURION_STORE=", "CTRN_CONTROL=/unused"}, tc.env...)...)
			out, err := cmd.CombinedOutput()
			if err != nil || string(out) != "store="+tc.want+"\n" {
				t.Fatalf("%q %v, want %s", out, err, tc.want)
			}
		})
	}
}

func TestInstallAndMoveKeepsTwoReleasesAndTheSettings(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	write(t, f.path("centurion/config.toml"), "mine")
	write(t, f.path("forma/repositories.json"), "mine")
	res, err := f.installer(releaseDir(t, "2", fake.Standard("2"))).Install(t.Context())
	if err != nil || res.Before != "1" || res.Release != "2" {
		t.Fatalf("%+v %v", res, err)
	}
	f.install(t, "3", fake.Standard("3"))
	m, _ := manifest.Read(f.home)
	if m.Release != "3" || m.PreviousRelease != "2" || exists(f.path("versions/1")) || !exists(f.path("versions/2")) {
		t.Fatalf("%+v", m)
	}
	if read(t, f.path("centurion/config.toml")) != "mine" || read(t, f.path("forma/repositories.json")) != "mine" {
		t.Fatal("settings or data were overwritten")
	}
}

func TestGoingBackNeedsNoDownload(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	f.install(t, "2", fake.Standard("2"))
	dir := releaseDir(t, "1", fake.Standard("1"))
	for _, p := range []string{"forma", "planar", "centurion", "centurion-explorer"} {
		if err := os.Remove(filepath.Join(dir, p+"-1-"+plat+".tar.gz")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "lgs-"+plat)); err != nil {
		t.Fatal(err)
	}
	f.self = "/nonexistent"
	in := f.installer(dir)
	in.Release, in.Restarted = "1", true
	if _, err := in.Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m, _ := manifest.Read(f.home); m.Release != "1" || m.PreviousRelease != "2" {
		t.Fatalf("%+v", m)
	}
}

func TestAChangedReleaseIsDownloadedAgain(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	write(t, f.path("versions/1/forma/bin/forma"), "damaged")
	f.install(t, "1", fake.Standard("1"))
	if got := read(t, f.path("versions/1/forma/bin/forma")); got != fake.Script("forma", "1") {
		t.Fatalf("not repaired: %q", got)
	}
	t.Run("a failure puts the changed one back", func(t *testing.T) {
		write(t, f.path("versions/1/forma/bin/forma"), "damaged")
		before := f.snapshot(t)
		afterSwitchFails(t)
		_, err := f.installer(releaseDir(t, "1", fake.Standard("1"))).Install(t.Context())
		wantError(t, err, "disk full")
		f.unchanged(t, before)
	})
}

func TestBadReleasesChangeNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		dir  func(t *testing.T) string
		err  string
	}{
		{"one name in two components", func(t *testing.T) string {
			c := fake.Standard("2")
			c["forma"]["bin/centurion"] = "x"
			return releaseDir(t, "2", c)
		}, "two components ship a program named centurion"},
		{"a component ships lgs", func(t *testing.T) string {
			c := fake.Standard("2")
			c["forma"]["bin/lgs"] = "x"
			return releaseDir(t, "2", c)
		}, "ships a program named lgs"},
		{"one share entry in two components", func(t *testing.T) string {
			c := fake.Standard("2")
			c["forma"]["share/centurion/other"] = "x"
			return releaseDir(t, "2", c)
		}, "two components ship a share entry named centurion"},
		{"a component is missing", func(t *testing.T) string {
			c := fake.Standard("2")
			delete(c, "planar")
			return releaseDir(t, "2", c)
		}, "has no planar"},
		{"a program is missing", func(t *testing.T) string {
			c := fake.Standard("2")
			delete(c["centurion"], "bin/centuriond")
			return releaseDir(t, "2", c)
		}, "missing executable centurion/bin/centuriond"},
		{"the page's program is missing", func(t *testing.T) string {
			c := fake.Standard("2")
			c["planar-explorer"] = map[string]string{"bin/other": "x"}
			return releaseDir(t, "2", c)
		}, "missing executable planar-explorer/bin/planar-explorer"},
		{"an archive's checksum is wrong", func(t *testing.T) string {
			d := releaseDir(t, "2", fake.Standard("2"))
			write(t, filepath.Join(d, "planar-2-"+plat+".tar.gz"), "truncated")
			return d
		}, "checksum mismatch for planar"},
		{"release.txt's checksum is wrong", func(t *testing.T) string {
			d := releaseDir(t, "2", fake.Standard("2"))
			write(t, filepath.Join(d, "release.txt"), read(t, filepath.Join(d, "release.txt"))+"# more\n")
			return d
		}, "release.txt checksum mismatch"},
		{"no checksum for lgs", func(t *testing.T) string {
			d := releaseDir(t, "2", fake.Standard("2"))
			sums, _, _ := strings.Cut(read(t, filepath.Join(d, "SHA256SUMS")), "\n")
			write(t, filepath.Join(d, "SHA256SUMS"), sums+"\n")
			return d
		}, "no checksum for lgs-"},
		{"lgs's checksum is wrong", func(t *testing.T) string {
			d := fake.Write(t, t.TempDir(), "2", plat, fake.Standard("2"), []byte("program v2"))
			write(t, filepath.Join(d, "lgs-"+plat), "other")
			return d
		}, "checksum mismatch for lgs-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			before := f.snapshot(t)
			_, err := f.installer(tc.dir(t)).Install(t.Context())
			wantError(t, err, tc.err)
			f.unchanged(t, before)
		})
	}
}

func TestForeignFilesAreNeverReplaced(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		make       func(t *testing.T, path string)
	}{
		{"a file in bin/", "bin/centuriond", func(t *testing.T, p string) { write(t, p, "mine") }},
		{"a link in bin/", "bin/forma", func(t *testing.T, p string) { os.Symlink("/somewhere/else", p) }},
		{"lgs in bin/", "bin/lgs", func(t *testing.T, p string) { write(t, p, "mine") }},
		{"a file in share/", "share/centurion", func(t *testing.T, p string) { write(t, p, "mine") }},
		{"a directory in share/", "share/centurion", func(t *testing.T, p string) { os.Mkdir(p, 0o755) }},
		{"a file where a home goes", "planar", func(t *testing.T, p string) { write(t, p, "mine") }},
		{"a folder where current goes", "current", func(t *testing.T, p string) { os.Mkdir(p, 0o755) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			p := f.path(tc.path)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			tc.make(t, p)
			before := f.snapshot(t)
			_, err := f.installer(releaseDir(t, "1", fake.Standard("1"))).Install(t.Context())
			if err == nil {
				t.Fatal("no error")
			}
			// Only the empty versions/ that the lock needs is new.
			if after := strings.Replace(f.snapshot(t), "versions/\n", "", 1); after != before {
				t.Fatalf("changed:\n%s\nwas:\n%s", after, before)
			}
		})
	}
	t.Run("a launcher someone changed", func(t *testing.T) {
		f := newFixture(t)
		f.install(t, "1", fake.Standard("1"))
		write(t, f.path("bin/forma"), "mine")
		before := f.snapshot(t)
		_, err := f.installer(releaseDir(t, "2", fake.Standard("2"))).Install(t.Context())
		wantError(t, err, "was not installed here")
		f.unchanged(t, before)
	})
}

func TestAnotherProgramsManifestIsRefused(t *testing.T) {
	f := newFixture(t)
	write(t, f.path("manifest.json"), `{"format": 1, "release": "1"}`)
	_, err := f.installer(releaseDir(t, "1", fake.Standard("1"))).Install(t.Context())
	wantError(t, err, "not written by lgs")
}

func TestFailureAfterTheSwitchPutsEverythingBack(t *testing.T) {
	without := func(rel string) fake.Components {
		c := fake.Standard(rel)
		delete(c["centurion"], "share/centurion/plugin.json")
		return c
	}
	extra := func(rel string) fake.Components {
		c := fake.Standard(rel)
		c["forma"]["bin/forma-extra"] = "x"
		return c
	}
	for _, tc := range []struct {
		name     string
		from, to fake.Components
	}{
		{"update", fake.Standard("1"), fake.Standard("2")},
		{"to a release without share", fake.Standard("1"), without("2")},
		{"from a release without share", without("1"), fake.Standard("2")},
		{"to a release with another program", fake.Standard("1"), extra("2")},
		{"to a release with a program less", extra("1"), fake.Standard("2")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", tc.from)
			before := f.snapshot(t)
			afterSwitchFails(t)
			_, err := f.installer(releaseDir(t, "2", tc.to)).Install(t.Context())
			wantError(t, err, "disk full")
			f.unchanged(t, before)
		})
	}
	t.Run("first install", func(t *testing.T) {
		f := newFixture(t)
		afterSwitchFails(t)
		_, err := f.installer(releaseDir(t, "1", fake.Standard("1"))).Install(t.Context())
		wantError(t, err, "disk full")
		for _, p := range []string{"current", "manifest.json", "versions/1", "bin", "share"} {
			if exists(f.path(p)) {
				t.Errorf("%s left behind", p)
			}
		}
	})
}

func TestWhatAnInterruptedRunLeftIsRemoved(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	left := []string{"versions/.staging-9-999", "versions/.aside-9", "share/.centurion.new", "share/.centurion.old"}
	for _, p := range left {
		write(t, f.path(p+"/stale"), "x")
	}
	f.install(t, "2", fake.Standard("2"))
	for _, p := range left {
		if exists(f.path(p)) {
			t.Errorf("%s was left", p)
		}
	}
}

func TestShareEntriesAreCopiesThatKeepTheirPath(t *testing.T) {
	f := newFixture(t)
	// Release 1 leaves versions/ after the second update.
	for _, rel := range []string{"1", "2", "3"} {
		f.install(t, rel, fake.Standard(rel))
		st, err := os.Lstat(f.path("share/centurion"))
		if err != nil || !st.IsDir() {
			t.Fatalf("share/centurion: %v %v", st, err)
		}
		if got := read(t, f.path("share/centurion/plugin.json")); got != "plugin-"+rel {
			t.Fatalf("plugin.json %q", got)
		}
	}
	c := fake.Standard("4")
	delete(c["centurion"], "share/centurion/plugin.json")
	f.install(t, "4", c)
	if entries, _ := os.ReadDir(f.path("share")); len(entries) != 0 {
		t.Fatalf("share/ holds %v", entries)
	}
}

func TestShareCopyKeepsLinksAndRefusesOtherFiles(t *testing.T) {
	// Release 1, kept as the previous one, is installed again from
	// versions/1, where the test adds an entry.
	setup := func(t *testing.T) (fixture, string) {
		f := newFixture(t)
		f.install(t, "1", fake.Standard("1"))
		f.install(t, "2", fake.Standard("2"))
		return f, f.path("versions/1/centurion/share/centurion")
	}
	t.Run("a link is copied as a link", func(t *testing.T) {
		f, src := setup(t)
		os.Symlink("plugin.json", filepath.Join(src, "alias.json"))
		f.install(t, "1", fake.Standard("1"))
		if got, err := os.Readlink(f.path("share/centurion/alias.json")); err != nil || got != "plugin.json" {
			t.Fatalf("alias.json -> %q, %v", got, err)
		}
	})
	t.Run("a named pipe is refused before anything changes", func(t *testing.T) {
		f, src := setup(t)
		if err := syscall.Mkfifo(filepath.Join(src, "pipe"), 0o644); err != nil {
			t.Fatal(err)
		}
		m := read(t, f.path("manifest.json"))
		_, err := f.installer(releaseDir(t, "1", fake.Standard("1"))).Install(t.Context())
		wantError(t, err, "pipe")
		if read(t, f.path("manifest.json")) != m || read(t, f.path("share/centurion/plugin.json")) != "plugin-2" {
			t.Fatal("the install changed")
		}
	})
}

func TestASecondRunIsRefusedWhileTheLockIsHeld(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	lf, err := os.Open(f.path(".lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	in := f.installer(releaseDir(t, "2", fake.Standard("2")))
	_, errInstall := in.Install(t.Context())
	errUninstall := in.Uninstall(t.Context())
	_, errCheck := in.Check(t.Context())
	for _, err := range []error{errInstall, errUninstall, errCheck} {
		if !errors.Is(err, ErrLocked) {
			t.Errorf("got %v, want ErrLocked", err)
		}
	}
}

func TestLgsIsReplacedFirst(t *testing.T) {
	released := func(t *testing.T) string {
		return fake.Write(t, t.TempDir(), "2", plat, fake.Standard("2"), []byte("program v2"))
	}
	t.Run("an update replaces lgs and asks to be run again", func(t *testing.T) {
		f := newFixture(t)
		f.install(t, "1", fake.Standard("1"))
		in := f.installer(released(t))
		if _, err := in.Install(t.Context()); !errors.Is(err, ErrRestart) {
			t.Fatalf("got %v, want ErrRestart", err)
		}
		m, _ := manifest.Read(f.home)
		if read(t, f.path("bin/lgs")) != "program v2" || m.ProgramSHA256 != fake.Sum([]byte("program v2")) || m.Release != "1" {
			t.Fatalf("%+v", m)
		}
		in.Restarted = true
		if _, err := in.Install(t.Context()); err != nil {
			t.Fatal(err)
		}
		if read(t, f.path("bin/lgs")) != "program v2" {
			t.Fatal("lgs was put back")
		}
	})
	t.Run("a first install puts the release's lgs in bin", func(t *testing.T) {
		f := newFixture(t)
		if _, err := f.installer(released(t)).Install(t.Context()); err != nil {
			t.Fatal(err)
		}
		if read(t, f.path("bin/lgs")) != "program v2" {
			t.Fatal("bin/lgs is not the release's")
		}
	})
}

// A release made before Planar Explorer lacks it: an install of one holds up,
// moves to a release with it, and back.
func TestAReleaseWithoutPlanarExplorer(t *testing.T) {
	without := func(rel string) fake.Components { return fake.WithoutPlanarExplorer(fake.Standard(rel)) }
	f := newFixture(t)
	page := func(want bool, dir string) {
		t.Helper()
		m, err := manifest.Read(f.home)
		if err != nil {
			t.Fatal(err)
		}
		listed := slices.ContainsFunc(m.Components, func(c manifest.Component) bool { return c.Name == "planar-explorer" })
		if listed != want || exists(f.path("bin/planar-explorer")) != want || exists(f.path("current/planar-explorer")) != want {
			t.Fatalf("Planar Explorer installed: listed %v, want %v", listed, want)
		}
		if r, said := f.check(t, dir); len(r.Problems) != 0 {
			t.Fatal(r.Problems, said)
		}
	}
	f.install(t, "1", without("1"))
	page(false, releaseDir(t, "1", without("1")))
	f.install(t, "2", without("2"))
	page(false, releaseDir(t, "2", without("2")))

	next := releaseDir(t, "3", fake.Standard("3"))
	if _, said := f.check(t, next); !strings.Contains(said, "planar-explorer: not installed -> 3") {
		t.Fatal(said)
	}
	f.install(t, "3", fake.Standard("3"))
	page(true, next)
	// Repaired as any other component.
	write(t, f.path("versions/3/planar-explorer/bin/planar-explorer"), "damaged")
	if r, _ := f.check(t, next); len(r.Problems) == 0 {
		t.Fatal("damage not found")
	}
	f.install(t, "3", fake.Standard("3"))
	page(true, next)

	f.install(t, "2", without("2"))
	page(false, releaseDir(t, "2", without("2")))
	f.install(t, "3", fake.Standard("3"))
	if err := f.installer(next).Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if exists(f.path("bin")) || exists(f.path("versions")) {
		t.Fatal("not removed")
	}
}

func (f fixture) check(t *testing.T, dir string) (Report, string) {
	t.Helper()
	*f.said = nil
	r, err := f.installer(dir).Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return r, strings.Join(*f.said, "\n")
}

func TestCheck(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	same, newer := releaseDir(t, "1", fake.Standard("1")), releaseDir(t, "2", fake.Standard("2"))

	for _, tc := range []struct{ name, dir, say string }{
		{"up to date", same, "release 1 is up to date"},
		{"another release", newer, "release 2 is available"},
		{"the source cannot be reached", "/nonexistent", "could not check for another release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := f.snapshot(t)
			r, said := f.check(t, tc.dir)
			if len(r.Problems) != 0 || !strings.Contains(said, tc.say) || !strings.Contains(said, "planar answers: planar 1") {
				t.Fatalf("%v\n%s", r.Problems, said)
			}
			f.unchanged(t, before)
		})
	}

	for _, tc := range []struct {
		name, problem string
		damage        func(t *testing.T, f fixture)
	}{
		{"a changed program", "differs from the release", func(t *testing.T, f fixture) {
			write(t, f.path("versions/1/planar/bin/planar"), "x")
		}},
		{"a missing launcher", "bin/forma is missing", func(t *testing.T, f fixture) { os.Remove(f.path("bin/forma")) }},
		{"a changed launcher", "not the launcher", func(t *testing.T, f fixture) { write(t, f.path("bin/forma"), "x") }},
		{"a changed lgs", "not the installed lgs", func(t *testing.T, f fixture) { write(t, f.path("bin/lgs"), "x") }},
		{"a changed plugin", "plugin.json differs", func(t *testing.T, f fixture) { write(t, f.path("share/centurion/plugin.json"), "x") }},
		{"current moved", "does not point at release 1", func(t *testing.T, f fixture) { os.Remove(f.path("current")) }},
		{"a missing home", "the forma home", func(t *testing.T, f fixture) { os.Remove(f.path("forma")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			tc.damage(t, f)
			before := f.snapshot(t)
			r, _ := f.check(t, same)
			if !slices.ContainsFunc(r.Problems, func(p string) bool { return strings.Contains(p, tc.problem) }) {
				t.Fatalf("problems %v, want %q", r.Problems, tc.problem)
			}
			f.unchanged(t, before)
		})
	}

	t.Run("a tool that does not answer", func(t *testing.T) {
		f := newFixture(t)
		c := fake.Standard("1")
		c["planar"]["bin/planar"] = "#!/bin/sh\nexit 1\n"
		f.install(t, "1", c)
		r, _ := f.check(t, same)
		if len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "planar --version failed") {
			t.Fatal(r.Problems)
		}
	})
}

func TestUninstallKeepsDataAndSettings(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	write(t, f.path("centurion/data/centurion.db"), "db")
	write(t, f.path("share/mine"), "x")
	write(t, f.path("bin/other"), "x")
	write(t, f.path("bin/forma"), "changed by the person")
	// Another install's settings must not steer the daemon that is stopped.
	other := t.TempDir()
	t.Setenv("CENTURION_HOME", other)
	t.Setenv("CENTURION_DATABASE", filepath.Join(other, "their.db"))
	if err := f.installer("").Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, line := range strings.Split(f.snapshot(t), "\n") {
		if line != "" {
			name, _, _ := strings.Cut(line, " ")
			left = append(left, name)
		}
	}
	want := []string{"./", "bin/", "bin/forma", "bin/other", "centurion/", "centurion/calls", "centurion/config.toml",
		"centurion/data/", "centurion/data/centurion.db", "forma/", "planar/", "share/", "share/mine"}
	if !slices.Equal(left, want) {
		t.Fatalf("left %v", left)
	}
	if got := read(t, f.path("centurion/calls")); got != "serve stop database=\n" {
		t.Fatalf("calls %q", got)
	}
	if exists(filepath.Join(other, "calls")) {
		t.Fatal("asked another home's daemon")
	}
}

func TestAFailureBeforeTheJournalLeavesNothingToTakeOver(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.home, "nowhere", "x"), f.path("bin")); err != nil {
		t.Fatal(err)
	}
	dir := releaseDir(t, "1", fake.Standard("1"))
	if _, err := f.installer(dir).Install(t.Context()); err == nil {
		t.Fatal("no error")
	}
	for _, p := range []string{journalName, "share/.centurion.new", "share"} {
		if exists(f.path(p)) {
			t.Errorf("%s was left", p)
		}
	}
	if err := os.Remove(f.path("bin")); err != nil {
		t.Fatal(err)
	}
	write(t, f.path("share/centurion/mine"), "mine")
	_, err := f.installer(dir).Install(t.Context())
	wantError(t, err, "was not installed here")
	if read(t, f.path("share/centurion/mine")) != "mine" {
		t.Fatal("their file changed")
	}
}

func TestAFailedFirstInstallKeepsALinkedBin(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), f.path("bin")); err != nil {
		t.Fatal(err)
	}
	afterSwitchFails(t)
	_, err := f.installer(releaseDir(t, "1", fake.Standard("1"))).Install(t.Context())
	wantError(t, err, "disk full")
	if !exists(f.path("bin")) {
		t.Fatal("their link was removed")
	}
}

// switchSteps are the names reached is called with, in order.
var switchSteps = []string{"journal", "current", "launchers", "aside", "shares", "import", "homes", "program", "manifest"}

func TestFailureAtEachSwitchStepPutsEverythingBack(t *testing.T) {
	for _, step := range switchSteps {
		t.Run(step, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			before := f.snapshot(t)
			switchFailsAt(t, step)
			_, err := f.installer(releaseDir(t, "2", fake.Standard("2"))).Install(t.Context())
			wantError(t, err, "disk full")
			f.unchanged(t, before)
		})
	}
}

// TestKilledRunHelper is the run that TestARunKilledAtEachStepIsFinished
// ends in the middle: it is this test binary, run again.
func TestKilledRunHelper(t *testing.T) {
	step := os.Getenv("LGS_TEST_EXIT_AT")
	if step == "" {
		t.Skip("run by another test")
	}
	reached = func(s string) error {
		if s == step {
			os.Exit(99)
		}
		return nil
	}
	in := &Installer{
		Home: os.Getenv("LGS_TEST_HOME"), Platform: plat, Self: os.Getenv("LGS_TEST_SELF"),
		Source: fetch.Dir{Path: os.Getenv("LGS_TEST_RELEASE")},
	}
	_, err := in.Install(t.Context())
	t.Fatalf("not ended at %s: %v", step, err)
}

// kill installs from dir in another process, which ends at step.
func (f fixture) kill(t *testing.T, dir, step string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestKilledRunHelper$")
	cmd.Env = append(os.Environ(), "LGS_TEST_EXIT_AT="+step, "LGS_TEST_HOME="+f.home,
		"LGS_TEST_SELF="+f.self, "LGS_TEST_RELEASE="+dir, "TMPDIR="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 99 {
		t.Fatalf("at %s: %v\n%s", step, err, out)
	}
}

func TestARunKilledAtEachStepIsFinished(t *testing.T) {
	// A loaded machine can be slow to start each new fake tool.
	wait := versionWait
	versionWait = 5 * time.Minute
	t.Cleanup(func() { versionWait = wait })
	// Release 2 adds a program and a share/ entry, and has another lgs.
	second := func() fake.Components {
		c := fake.Standard("2")
		c["forma"]["bin/forma-extra"] = "x"
		c["forma"]["share/forma/a"] = "a"
		return c
	}
	released := func(t *testing.T, rel, program string, c fake.Components) string {
		return fake.Write(t, t.TempDir(), rel, plat, c, []byte(program))
	}
	for _, step := range switchSteps {
		for _, again := range []string{"2", "3"} {
			for _, first := range []bool{true, false} {
				t.Run(fmt.Sprintf("first=%v at %s then %s", first, step, again), func(t *testing.T) {
					f := newFixture(t)
					if !first {
						f.install(t, "1", fake.Standard("1"))
					}
					// The running program is release 2's, as after lgs replaced itself.
					write(t, f.self, "program v2")
					in := released(t, "2", "program v2", second())
					if !first {
						m, _ := manifest.Read(f.home)
						if err := f.installer("").replaceProgram(f.self, m); err != nil {
							t.Fatal(err)
						}
					}
					f.kill(t, in, step)
					if again == "3" {
						// A later release, whose share/ content differs.
						c := second()
						c["centurion"]["share/centurion/plugin.json"] = "plugin-3"
						write(t, f.self, "program v3")
						in = released(t, "3", "program v3", c)
					}
					i := f.installer(in)
					i.Restarted = true
					if _, err := i.Install(t.Context()); err != nil {
						t.Fatal(err)
					}
					// The release installed before is kept: 2 when the killed
					// run got as far as recording it and another follows.
					before := "1"
					if step == "manifest" && again == "3" {
						before = "2"
					}
					if m, _ := manifest.Read(f.home); !first && (m.PreviousRelease != before || !exists(f.path("versions/"+before))) {
						t.Fatalf("previous %q, want %s", m.PreviousRelease, before)
					}
					r, said := f.check(t, in)
					if len(r.Problems) != 0 || r.Release != again {
						t.Fatalf("%v\n%s", r.Problems, said)
					}
					for _, p := range []string{journalName, "share/.centurion.old", "share/.centurion.new", "share/.forma.old"} {
						if exists(f.path(p)) {
							t.Errorf("%s was left", p)
						}
					}
				})
			}
		}
	}
}

// What the person made after a run was killed is not taken for the run's.
func TestAShareMadeAfterAKilledRunIsKept(t *testing.T) {
	f := newFixture(t)
	f.kill(t, releaseDir(t, "1", fake.Standard("1")), "journal")
	mine := f.path("share/centurion/mine")
	write(t, mine, "mine")
	_, err := f.installer(releaseDir(t, "1", fake.Standard("1"))).Install(t.Context())
	if err == nil || !strings.Contains(err.Error(), "was not installed here") || !exists(mine) {
		t.Fatal(err, exists(mine))
	}
}

func TestPartialFilesOfAKilledRunAreRemoved(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	left := []string{"bin/.partial-lgs-123", "bin/.partial-forma-9", ".partial-manifest.json-7", ".partial-.switch.json-7"}
	kept := []string{"bin/.partial-other-123", ".partial-manifest.json-mine"}
	put := func() {
		for _, p := range append(left, kept...) {
			write(t, f.path(p), "x")
		}
	}
	look := func(after string) {
		for _, p := range left {
			if exists(f.path(p)) {
				t.Errorf("%s was left by %s", p, after)
			}
		}
		for _, p := range kept {
			if !exists(f.path(p)) {
				t.Errorf("%s was removed by %s", p, after)
			}
		}
	}
	put()
	f.install(t, "2", fake.Standard("2"))
	look("install")
	put()
	if err := f.installer("").Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	look("uninstall")
}

func TestUninstallAfterAKilledUpdate(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	c := fake.Standard("2")
	c["forma"]["bin/forma-extra"] = "x"
	c["forma"]["share/forma/a"] = "a"
	f.kill(t, releaseDir(t, "2", c), "shares")
	if err := f.installer("").Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"bin", "share", journalName} {
		if exists(f.path(p)) {
			t.Errorf("%s was left", p)
		}
	}
}

// A share/ or versions/ that is a link leads to someone else's files.
func TestALinkedFolderIsLeftAlone(t *testing.T) {
	for _, tc := range []struct{ folder, theirs string }{
		{"share", "centurion/mine"},
		{"versions", "photos/mine"},
	} {
		t.Run(tc.folder, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			stuff := t.TempDir()
			write(t, filepath.Join(stuff, filepath.FromSlash(tc.theirs)), "theirs")
			if err := os.RemoveAll(f.path(tc.folder)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(stuff, f.path(tc.folder)); err != nil {
				t.Fatal(err)
			}
			keeps := func() {
				t.Helper()
				if got := read(t, filepath.Join(stuff, filepath.FromSlash(tc.theirs))); got != "theirs" {
					t.Fatalf("%q", got)
				}
				if entries, _ := os.ReadDir(stuff); len(entries) != 1 {
					t.Fatalf("their folder holds %v", entries)
				}
			}
			for _, rel := range []string{"1", "2"} {
				i := f.installer(releaseDir(t, rel, fake.Standard(rel)))
				i.Restarted = true
				_, err := i.Install(t.Context())
				wantError(t, err, "not a folder lgs made")
				keeps()
			}
			r, _ := f.check(t, releaseDir(t, "1", fake.Standard("1")))
			if !slices.ContainsFunc(r.Problems, func(p string) bool { return strings.Contains(p, "not a folder lgs made") }) {
				t.Fatal(r.Problems)
			}
			if err := f.installer("").Uninstall(t.Context()); err != nil {
				t.Fatal(err)
			}
			keeps()
		})
	}
}

// Planar's map opens a project with the forma it finds on PATH.
func TestPlanarFindsTheInstallsForma(t *testing.T) {
	f := newFixture(t)
	c := fake.Standard("1")
	c["planar"]["bin/planar"] = "#!/bin/sh\ncommand -v forma\n"
	f.install(t, "1", c)
	cmd := exec.Command(f.path("bin/planar"))
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	got, err := cmd.Output()
	if want := f.path("bin/forma") + "\n"; err != nil || string(got) != want {
		t.Errorf("%q, %v, want %q", got, err, want)
	}
}

// Forma starts Centurion itself, so its launcher says which and where.
func TestFormaGetsTheInstallsCenturion(t *testing.T) {
	// A Forma with config knows the variable of an installed default; an
	// earlier one knows CENTURION only, and exits 2 for config.
	says := "echo \"$CENTURION_HOME|$FORMA_INSTALLED_CENTURION|$CENTURION|$FORMA_LAUNCHER\"\n"
	for release, script := range map[string]string{
		"new":     "#!/bin/sh\n" + says,
		"earlier": "#!/bin/sh\n[ \"${1:-}\" != config ] || exit 2\n" + says,
	} {
		f := newFixture(t)
		c := fake.Standard("1")
		c["forma"]["bin/forma"] = script
		f.install(t, "1", c)
		home, installed := f.path("centurion"), f.path("bin/centurion")
		override := ""
		if release == "earlier" {
			override = installed
		}
		for want, env := range map[string][]string{
			home + "|" + installed + "|" + override: nil,
			"/mine|" + installed + "|/other":        {"CENTURION_HOME=/mine", "CENTURION=/other"},
		} {
			cmd := exec.Command(f.path("bin/forma"))
			cmd.Env = append(os.Environ(), append([]string{"CENTURION_HOME=", "CENTURION=", "FORMA_LAUNCHER=", "FORMA_INSTALLED_CENTURION=", "CTRN_CONTROL=/unused"}, env...)...)
			out, err := cmd.CombinedOutput()
			want += "|" + f.path("bin/forma")
			if err != nil || string(out) != want+"\n" {
				t.Errorf("%s Forma: %q %v, want %s", release, out, err, want)
			}
		}
	}
}

// A step of a workflow of Forma's is told where Planar keeps its registry from
// what forma has: with nothing said it takes ~/.planar, not the install's.
func TestFormaGetsTheInstallsPlanarHome(t *testing.T) {
	f := newFixture(t)
	c := fake.Standard("1")
	c["forma"]["bin/forma"] = "#!/bin/sh\necho \"$PLANAR_HOME\"\n"
	f.install(t, "1", c)
	for want, env := range map[string]string{f.path("planar"): "PLANAR_HOME=", "/mine": "PLANAR_HOME=/mine"} {
		cmd := exec.Command(f.path("bin/forma"))
		cmd.Env = append(os.Environ(), env, "CTRN_CONTROL=/unused")
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != want+"\n" {
			t.Errorf("%q %v, want %s", out, err, want)
		}
	}
}

func TestAnInstallHoldsThePlugin(t *testing.T) {
	const skill = "share/legatus/plugins/legatus/skills/settings/SKILL.md"
	f := newFixture(t)
	release := func(rel string) string {
		comps := fake.WithWorkflows(fake.Standard(rel), "legatus")
		comps["legatus"][skill] = "skill of " + rel
		comps["legatus"]["share/legatus/.claude-plugin/marketplace.json"] = "{}"
		return releaseDir(t, rel, comps)
	}
	for _, rel := range []string{"1", "2"} {
		if _, err := f.installer(release(rel)).Install(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := read(t, f.path(skill)); got != "skill of "+rel {
			t.Fatal(got)
		}
		if !exists(f.path("share/legatus/.claude-plugin/marketplace.json")) {
			t.Fatal("no marketplace file")
		}
	}
	if err := f.installer(release("2")).Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if exists(f.path(skill)) {
		t.Fatal("the plugin is left after uninstall")
	}
}
