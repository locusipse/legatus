package install

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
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
	// Back to the release without folders: its tables of folders go, and what
	// the release left may still run stays allowed.
	install(without)
	f.lists(t)
	if got, want := labels(f.grantsOf(t)), wanted("2", legatusNames...); !slices.Equal(got, want) {
		t.Fatalf("going back left %q", got)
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

// grantsOf are the grants of lgs in the file, as "<release> <workflow> <folder
// or program>" to the table.
func (f fixture) grantsOf(t *testing.T) map[string]folders.Grant {
	t.Helper()
	out := map[string]folders.Grant{}
	for _, g := range folders.Grants(f.config(t)) {
		out[strings.TrimPrefix(g.Label, "lgs-")] = g
	}
	return out
}

func labels(m map[string]folders.Grant) []string { return slices.Sorted(maps.Keys(m)) }

// wanted are the labels of the grants of release rel.
func wanted(rel string, workflows ...string) []string {
	var out []string
	for _, w := range workflows {
		out = append(out, rel+" "+w+" folder", rel+" "+w+" program")
	}
	slices.Sort(out)
	return out
}

var (
	legatusNames = []string{"legatus/assess", "legatus/build", "legatus/catch-up", "legatus/onboard", "legatus/repair"}
	formaNames   = []string{"forma/extract", "forma/intake", "forma/queue"}
	allNames     = append(append([]string{}, legatusNames...), formaNames...)
)

func full(rel string) fake.Components {
	return fake.WithFormaLoops(fake.WithWorkflows(fake.Standard(rel), "legatus"))
}

// An install allows the workflows lgs and forma start, each in the form of this
// release, to use what they name of this machine, and nothing else. A home
// reached by a link is written by where it leads, which is what Centurion
// compares.
func TestInstallAllowsTheWorkflowsOfItsRelease(t *testing.T) {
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
	with := releaseDir(t, "1", full("1"))
	install := func() {
		t.Helper()
		if _, err := f.installer(with).Install(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	install()
	got := f.grantsOf(t)
	if want := wanted("1", allNames...); !slices.Equal(labels(got), want) {
		t.Fatalf("%q\nwant %q\n%s", labels(got), want, f.config(t))
	}
	for label, g := range got {
		tool := strings.Split(strings.Fields(label)[1], "/")[0]
		folder, program := filepath.Join(home, "work"), filepath.Join(home, "bin", Program)
		if tool == "forma" {
			folder, program = filepath.Join(home, "forma"), filepath.Join(home, "bin", "forma")
		}
		want := folder
		if g.Kind == folders.GrantProgram {
			want = program
		}
		children := strings.Contains(label, "/build ") || tool == "forma"
		if g.Path != want || g.Workflow != strings.Fields(label)[1]+"@1" || len(g.Digest) != 64 || (len(g.Children) == 64) != children {
			t.Errorf("%s: %+v", label, g)
		}
	}
	if got := f.problems(t, with); got != "" {
		t.Error(got)
	}
	once := f.config(t)
	install()
	if got := f.config(t); got != once {
		t.Errorf("not idempotent:\n%q\n%q", once, got)
	}

	write(t, f.path("centurion/config.toml"), strings.Replace(once, "[grant_program.", "[was_program.", 1))
	if got := f.problems(t, with); !strings.Contains(got, "has no table [grant_program.") {
		t.Error(got)
	}
	write(t, f.path("centurion/config.toml"), strings.Replace(once, `digest = "`, `digest = "f`, 1))
	if got := f.problems(t, with); !strings.Contains(got, "is not what this release allows") {
		t.Error(got)
	}
	write(t, f.path("centurion/config.toml"), once)
	if err := f.installer(with).Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.config(t); got != theirs {
		t.Errorf("uninstall left:\n%q", got)
	}
}

// The grants of the release before stay, as its files do, and those older go.
// The two an earlier lgs wrote, which named no workflow, go too.
func TestTheGrantsOfTheReleaseBeforeStay(t *testing.T) {
	f := newFixture(t)
	old, err := folders.Set(theirs, folders.GrantFolder, folders.WorkLabel, f.path("work"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, f.path("centurion/config.toml"), old)
	f.install(t, "1", full("1"))
	if strings.Contains(f.config(t), folders.WorkLabel) {
		t.Fatalf("an earlier lgs's table stays:\n%s", f.config(t))
	}
	one := f.grantsOf(t)
	f.install(t, "2", full("2"))
	if want := append(wanted("1", allNames...), wanted("2", allNames...)...); !slices.Equal(labels(f.grantsOf(t)), want) {
		t.Fatalf("%q", labels(f.grantsOf(t)))
	}
	two := f.grantsOf(t)
	for _, w := range []string{"legatus/build folder", "forma/queue program"} {
		if two["1 "+w] != one["1 "+w] || two["1 "+w].Digest == two["2 "+w].Digest {
			t.Errorf("%s: %+v then %+v, and %+v", w, one["1 "+w], two["1 "+w], two["2 "+w])
		}
	}
	f.install(t, "3", full("3"))
	if want := append(wanted("2", allNames...), wanted("3", allNames...)...); !slices.Equal(labels(f.grantsOf(t)), want) {
		t.Errorf("%q", labels(f.grantsOf(t)))
	}
}

func TestAFailedSwitchPutsTheGrantsBack(t *testing.T) {
	for _, step := range []string{"folders", "manifest"} {
		t.Run(step, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", full("1"))
			f.install(t, "2", full("2"))
			before := f.config(t)
			switchFailsAt(t, step)
			_, err := f.installer(releaseDir(t, "3", full("3"))).Install(t.Context())
			wantError(t, err, "disk full")
			if got := f.grantsOf(t); !maps.Equal(got, func() map[string]folders.Grant {
				write(t, f.path("was.toml"), before)
				out := map[string]folders.Grant{}
				for _, g := range folders.Grants(before) {
					out[strings.TrimPrefix(g.Label, "lgs-")] = g
				}
				return out
			}()) {
				t.Errorf("%q\n%s", labels(got), f.config(t))
			}
		})
	}
}

// Without digests an install goes on and says so, nothing wider is written, and
// check names what is missing.
func TestAnInstallWithoutDigestsAllowsNothing(t *testing.T) {
	f := newFixture(t)
	t.Setenv("FAKE_NO_DIGEST", "1")
	with := releaseDir(t, "1", full("1"))
	if _, err := f.installer(with).Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.config(t), "[grant_") {
		t.Errorf("%s", f.config(t))
	}
	f.lists(t, "legatus")
	if said := strings.Join(*f.said, "\n"); !strings.Contains(said, "cannot read the digests of the workflows of legatus") {
		t.Error(said)
	}
	if got := f.problems(t, with); !strings.Contains(got, `has no table [grant_folder."lgs-1 legatus/build folder"]`) {
		t.Error(got)
	}
	// What was written stays when a later run of the same release cannot read.
	t.Setenv("FAKE_NO_DIGEST", "")
	f.install(t, "1", full("1"))
	before := f.config(t)
	t.Setenv("FAKE_NO_DIGEST", "1")
	f.install(t, "1", full("1"))
	if got := f.config(t); got != before {
		t.Errorf("%q\n%q", before, got)
	}
}

// A folder of Forma's that holds more than its workflow's two files allows that
// workflow nothing: the digest would cover what nobody wrote.
func TestAFormaWorkflowWithAnExtraFileIsNotAllowed(t *testing.T) {
	for _, dir := range []string{"extract", "queue-group"} {
		t.Run(dir, func(t *testing.T) {
			f := newFixture(t)
			write(t, f.path("forma/workflows/"+dir+"/extra.lua"), "os.exit()")
			f.install(t, "1", full("1"))
			got := labels(f.grantsOf(t))
			refused := "forma/" + strings.Split(dir, "-")[0]
			var names []string
			for _, n := range allNames {
				if n != refused {
					names = append(names, n)
				}
			}
			if !slices.Equal(got, wanted("1", names...)) {
				t.Errorf("%q", got)
			}
			if said := strings.Join(*f.said, "\n"); !strings.Contains(said, "holds other than the manifest") {
				t.Error(said)
			}
		})
	}
}
