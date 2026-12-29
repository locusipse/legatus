package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
	"github.com/locusipse/legatus/internal/folders"
)

// theirs is what a person wrote: a comment, a folder of their own and no
// newline at the end.
const theirs = "# mine\n[daemon]\nidle_exit = \"9m\" # why\n\n[workflow_folder.\"acme\"]\npath = '/opt/acme'"

func (f fixture) config(t *testing.T) string { return read(t, f.path("centurion/config.toml")) }

func (f fixture) lists(t *testing.T, tools ...string) {
	t.Helper()
	text := f.config(t)
	for _, tool := range folders.Tools {
		path, ok := folders.Get(text, folders.WorkflowFolder, folders.Label(tool))
		want := false
		for _, w := range tools {
			want = want || w == tool
		}
		if ok != want || ok && path != folders.Path(f.home, tool) {
			t.Fatalf("%s: listed %v at %q:\n%s", tool, ok, path, text)
		}
	}
}

func (f fixture) problems(t *testing.T, dir string) string {
	t.Helper()
	r, err := f.installer(dir).Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(r.Problems, "\n")
}

func TestTheTablesFollowTheRelease(t *testing.T) {
	f := newFixture(t)
	write(t, f.path("centurion/config.toml"), theirs)
	without := releaseDir(t, "1", fake.Standard("1"))
	with := releaseDir(t, "2", fake.WithWorkflows(fake.Standard("2"), "forma", "legatus"))
	install := func(dir string) {
		t.Helper()
		if _, err := f.installer(dir).Install(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	install(without)
	if got := f.config(t); got != theirs {
		t.Fatalf("a release without folders changed the file:\n%q", got)
	}
	install(with)
	f.lists(t, "forma", "legatus")
	if got := f.config(t); !strings.HasPrefix(got, theirs) || !exists(f.path("share/legatus/workflows/workflows.json")) {
		t.Fatalf("%q", got)
	}
	once := f.config(t)
	install(with)
	if got := f.config(t); got != once {
		t.Fatalf("not idempotent:\n%q\n%q", once, got)
	}
	if got := f.problems(t, with); got != "" {
		t.Fatal(got)
	}
	// Back to the release without folders.
	install(without)
	if got := f.config(t); got != theirs {
		t.Fatalf("going back left:\n%q", got)
	}
	install(with)
	if err := f.installer(with).Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.config(t); got != theirs {
		t.Fatalf("uninstall left:\n%q", got)
	}
}

func TestAFailedSwitchPutsTheTablesBack(t *testing.T) {
	for _, step := range []string{"folders", "manifest"} {
		t.Run(step, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.WithWorkflows(fake.Standard("1"), "legatus"))
			before := f.snapshot(t)
			switchFailsAt(t, step)
			_, err := f.installer(releaseDir(t, "2", fake.WithWorkflows(fake.Standard("2"), "forma"))).Install(t.Context())
			wantError(t, err, "disk full")
			f.unchanged(t, before)
		})
	}
}

func TestCheckReportsTheFolders(t *testing.T) {
	f := newFixture(t)
	dir := releaseDir(t, "1", fake.WithWorkflows(fake.Standard("1"), "planar", "legatus"))
	if _, err := f.installer(dir).Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	good := f.config(t)
	p := f.path("centurion/config.toml")

	write(t, p, DefaultConfig)
	got := f.problems(t, dir)
	for _, want := range []string{`no table [workflow_folder."lgs-planar"]`, `no table [workflow_folder."lgs-legatus"]`, "does not list the workflows of legatus"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	write(t, p, strings.Replace(good, "/share/planar/", "/elsewhere/", 1))
	if got := f.problems(t, dir); !strings.Contains(got, "points at") {
		t.Error(got)
	}
	write(t, p, good)

	write(t, f.path("centurion/listing.json"), `{"format":"centurion.workflows.v1",
	 "folders":[{"entry":"lgs-planar","problems":[]},{"entry":"lgs-legatus","problems":[]},{"entry":"acme","problems":["gone"]}],
	 "workflows":[{"name":"legatus/repair","path":"/p","entry":"lgs-legatus","problems":["bad manifest"]},
	  {"name":null,"path":"/q","entry":"acme","problems":["not ours"]}]}`)
	got = f.problems(t, dir)
	if got != "workflow legatus/repair: bad manifest" {
		t.Errorf("problems: %q", got)
	}
	if said := strings.Join(*f.said, "\n"); !strings.Contains(said, "not ours") {
		t.Error(said)
	}
	if err := os.Remove(f.path("centurion/listing.json")); err != nil {
		t.Fatal(err)
	}
	if got := f.problems(t, dir); got != "" {
		t.Error(got)
	}
}

// An install lists what Legatus's own workflows name of this machine, its
// program and the folder it runs in, and nothing else. A home reached by a link
// is listed by where it leads, which is what Centurion compares.
func TestInstallListsItsProgramAndWorkFolder(t *testing.T) {
	f := newFixture(t)
	link := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(f.home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.home, link); err != nil {
		t.Fatal(err)
	}
	home, err := filepath.EvalSymlinks(f.home)
	if err != nil {
		t.Fatal(err)
	}
	f.home = link
	write(t, f.path("centurion/config.toml"), theirs)
	want := map[string][2]string{
		"grant_folder":  {"lgs-work", filepath.Join(home, "work")},
		"grant_program": {"lgs-program", filepath.Join(home, "bin", Program)},
	}
	check := func() {
		t.Helper()
		text := f.config(t)
		for kind, w := range want {
			if got, ok := folders.Get(text, kind, w[0]); !ok || got != w[1] {
				t.Errorf("%s: %q %v, not %q:\n%s", kind, got, ok, w[1], text)
			}
			if n := strings.Count(text, "["+kind); n != 1 {
				t.Errorf("%d tables of %s:\n%s", n, kind, text)
			}
		}
	}
	with := releaseDir(t, "1", fake.WithWorkflows(fake.Standard("1"), "forma", "legatus"))
	install := func(dir string) {
		t.Helper()
		if _, err := f.installer(dir).Install(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	install(with)
	check()
	if got := f.problems(t, with); got != "" {
		t.Error(got)
	}
	once := f.config(t)
	install(with)
	if got := f.config(t); got != once {
		t.Errorf("not idempotent:\n%q\n%q", once, got)
	}
	good := once
	write(t, f.path("centurion/config.toml"), strings.Replace(good, "[grant_program.", "[was_program.", 1))
	if got := f.problems(t, with); !strings.Contains(got, `no table [grant_program."lgs-program"]`) {
		t.Error(got)
	}
	write(t, f.path("centurion/config.toml"), good)

	// A release without Legatus's workflows needs neither.
	install(releaseDir(t, "2", fake.Standard("2")))
	if got := f.config(t); got != theirs {
		t.Errorf("a release without them left:\n%q", got)
	}
	install(with)
	if err := f.installer(with).Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.config(t); got != theirs {
		t.Errorf("uninstall left:\n%q", got)
	}
}
