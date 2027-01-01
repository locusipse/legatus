//go:build darwin || linux

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/faketerm"
	"github.com/locusipse/legatus/internal/profile"
)

const (
	deskSystem = "SYS-00000000-0000-7000-8000-000000000041"
	deskModel  = "DM-00000000-0000-7000-8000-000000000042"
	deskSearch = "LIB-00000000-0000-7000-8000-000000000043"
	deskLoans  = "SVC-00000000-0000-7000-8000-000000000044"
)

// desk makes a project of one repository whose system "shelf" has three
// units, one requiring the next, with their specs, and returns its folder and
// the repository.
func (w *world) desk() (folder, repo string) {
	w.t.Helper()
	repo = filepath.Join(w.root, "desk")
	if err := os.Mkdir(repo, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.run(repo, "git", "init", "-q")
	w.run(repo, "git", "commit", "-q", "--allow-empty", "-m", "start")
	w.forma(repo, "project", "new", "--name", "desk")
	folder = filepath.Join(w.root, ".legatus", "forma", "projects", "desk")
	products, _ := filepath.Glob(filepath.Join(folder, "graph", "PROD-*"))
	if len(products) != 1 {
		w.t.Fatal("no product in", folder)
	}
	node := func(id, kind, name, parent string, more map[string]any) {
		more["intent"] = "It is " + name + "."
		if kind != "system" {
			more["pattern"] = map[string]any{"name": "plain", "version": "1"}
		}
		w.node(folder, id, kind, name, parent, more)
	}
	requires := func(id, name string) []any {
		return []any{map[string]any{"node": id, "uses": []any{map[string]any{"name": name}}}}
	}
	node(deskSystem, "system", "shelf", filepath.Base(products[0]), map[string]any{"invariants": []string{"A book is never lost."}})
	node(deskModel, "data-model", "model", deskSystem, map[string]any{
		"exposes": []any{map[string]any{"names": []string{"Book"}}}, "invariants": []string{"`test -f shelf.model.txt` succeeds"}})
	node(deskSearch, "library", "search", deskSystem, map[string]any{"requires": requires(deskModel, "Book"),
		"exposes": []any{map[string]any{"names": []string{"find"}}}, "invariants": []string{"Search never writes."}})
	node(deskLoans, "service", "loans", deskSystem, map[string]any{"requires": requires(deskSearch, "find"),
		"invariants": []string{"A loan names one book."}})
	w.forma(folder, "fmt", folder)
	w.forma(folder, "spec", folder)
	w.profiled(folder, "desk")
	w.run(folder, "git", "add", "--all")
	w.run(folder, "git", "commit", "-q", "-m", "the graph")
	w.allowed("test", "sleep")
	return folder, repo
}

func TestBuildWithTheRealPrograms(t *testing.T) {
	// The stand-in's builder writes a file named after its unit.
	w := newInstall(t, fakehost.Replies{})
	// The first build of a project asks for the programs its commands name.
	w.asks = true
	_, repo := w.desk()
	head := w.head(repo)
	branches := func() string {
		return w.run(repo, "git", "for-each-ref", "--format=%(refname:short)", "refs/heads/forma")
	}
	// The rehearsals make their folders here and nowhere else.
	tmp := filepath.Join(w.root, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	w.setenv("TMPDIR", tmp)

	term := faketerm.Start(t, w.lgsIn(repo, "build"))
	term.Wait("asks to be allowed")
	says(t, term, "to run the program", "/test")
	approve(term)
	term.Wait("Approve to start")
	for range 4 {
		term.Send("\x1b[6~")
	}
	for _, want := range []string{"Build 3 units", "Wave 3", "forma/build-1", "Rehearsal: passed", "may cost at most 10.00 USD"} {
		if !strings.Contains(flat(term.Text()), want) {
			t.Errorf("no %q in\n%s", want, term.Text())
		}
	}
	if branches() != "" || w.head(repo) != head {
		t.Fatal("written before the approval: " + branches())
	}
	note := regexp.MustCompile(`\(To make one a part's check: [^)]*\)`).FindString(flat(term.Text()))
	decide(term, false, "not yet")
	allowedThen(t, term, "you did not approve: not yet")
	if turns, err := fakehost.Budgets(w.root); err != nil || len(turns) != 0 || branches() != "" {
		t.Fatal(turns, err, branches())
	}
	// What is said of the eval that no build runs names commands, and they run.
	commands := quoted.FindAllStringSubmatch(note, -1)
	if len(commands) != 2 {
		t.Fatalf("the commands in %q: %q", note, commands)
	}
	for _, c := range commands {
		w.runsAsPrinted(repo, c[1], nil)
	}

	term = faketerm.Start(t, w.lgsIn(repo, "build"))
	term.Wait("Approve to start")
	approve(term)
	finished(t, term, "Built: shelf.model")
	if got := branches(); got != "forma/build-1\n" {
		t.Fatal(got)
	}
	log := w.run(repo, "git", "log", "--format=%s", "forma/build-1")
	for _, unit := range []string{"Build: shelf.model", "Build: shelf.search", "Build: shelf.loans"} {
		if !strings.Contains(log, unit) {
			t.Error("no", unit, "in", log)
		}
	}
	if w.head(repo) != head {
		t.Error("the checkout moved")
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, "lgs-rehearsal-*")); len(left) != 0 {
		t.Error("a rehearsal left its folder:", left)
	}

	// Again: nothing to build, and no run.
	out, err := w.lgsIn(repo, "build").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "there is nothing to build") {
		t.Fatal(err, string(out))
	}
}

// A unit that keeps failing stops the units that require it, and nothing is
// committed for them; and what changes under a run at its question stops it.
func TestAFailingBuildWithTheRealPrograms(t *testing.T) {
	// The builder of the first unit never writes the file its eval looks for.
	w := newInstall(t, fakehost.Replies{Build: map[string]map[string]string{"shelf.model": {"wrong.txt": "x\n"}}})
	_, repo := w.desk()
	log := func() string {
		return w.run(repo, "git", "log", "--all", "--format=%s")
	}

	term := faketerm.Start(t, w.lgsIn(repo, "build"))
	term.Wait("Approve to start")
	approve(term)
	code := term.Exit()
	if code != ExitFailed || !strings.Contains(flat(term.Text()), "no unit passed: shelf.model") {
		t.Fatalf("exit %d\n%s", code, term.Text())
	}
	if strings.Contains(log(), "Build:") || strings.Count(w.run(repo, "git", "worktree", "list"), "\n") != 1 {
		t.Fatal(log(), w.run(repo, "git", "worktree", "list"))
	}

	term = faketerm.Start(t, w.lgsIn(repo, "build"))
	term.Wait("Approve to start")
	// The failed build made its branch, with nothing on it.
	w.run(repo, "git", "checkout", "-q", "-b", "forma/build-2")
	approve(term)
	if code := term.Exit(); code != ExitFailed || !strings.Contains(flat(term.Text()), "forma/build-2") || strings.Contains(log(), "Build:") {
		t.Fatalf("exit %d\n%s", code, term.Text())
	}
}

// profiled gives a project an approved profile of its repositories, which names
// no command and is never out of date, so that a build asks only its own
// questions.
func (w *world) profiled(folder string, repositories ...string) {
	w.t.Helper()
	for _, name := range repositories {
		// One that is made later is profiled then.
		repo := filepath.Join(w.root, name)
		if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
			continue
		}
		if err := profile.Keep(folder, profile.Entry{Repository: name, Branch: strings.TrimSpace(w.run(repo, "git", "symbolic-ref", "--short", "HEAD")),
			Commit: w.head(repo), Commands: []profile.Command{}}); err != nil {
			w.t.Fatal(err)
		}
	}
}

// With no profile, a build first has one drafted, which the person approves,
// and then asks its own question.
func TestABuildDraftsAMissingProfile(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Assess: map[string][]fakehost.Assess{"desk": {{
		Commands: []map[string]any{{"argv": []string{"test"}, "heavy": true, "timeout_seconds": 60}}, Why: "A stand-in."}}}})
	folder, repo := w.desk()
	if err := os.Remove(profile.Path(folder)); err != nil {
		t.Fatal(err)
	}
	term := faketerm.Start(t, w.lgsIn(repo, "build"))
	term.Wait("there is no profile of desk yet")
	term.Wait("test: heavy, at most 1m0s")
	approve(term)
	term.Wait("Approve to start")
	term.Send("q")
	term.Exit()
	doc, err := profile.Load(folder)
	if err != nil || len(doc.Profiles) != 1 || !doc.Profiles[0].Commands[0].Heavy {
		t.Fatal(doc, err)
	}
}

// The time the profile gives a command reaches the steps that run it, through
// the run's input and the workflows: model's eval passes with five minutes and
// cannot with one second, so nothing is built.
func TestABuildEndsACommandAtTheProfilesLimit(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	folder, repo := w.desk()
	w.node(folder, deskModel, "data-model", "model", deskSystem, map[string]any{"intent": "It is model.",
		"pattern": map[string]any{"name": "plain", "version": "1"}, "exposes": []any{map[string]any{"names": []string{"Book"}}},
		"invariants": []string{"`sleep 3` succeeds"}})
	w.forma(folder, "fmt", folder)
	w.forma(folder, "spec", folder)
	w.commit(folder, "a slow eval")
	if err := profile.Keep(folder, profile.Entry{Repository: "desk", Branch: strings.TrimSpace(w.run(repo, "git", "symbolic-ref", "--short", "HEAD")),
		Commit: w.head(repo), Commands: []profile.Command{{Argv: []string{"sleep"}, TimeoutSeconds: 1}}}); err != nil {
		t.Fatal(err)
	}
	term := faketerm.Start(t, w.lgsIn(repo, "build"))
	term.Wait("Approve to start")
	approve(term)
	term.Wait("no unit passed")
	term.Exit()
}

// grantList is what `centurion grant list --json` prints.
func (w *world) grantList() string {
	w.t.Helper()
	return w.run(w.root, filepath.Join(w.root, ".legatus", "bin", "centurion"), "grant", "list", "--json")
}

// listedByTheInstall fails unless each workflow the install lists has its
// folder and its program in the list, and both hold.
func (w *world) listedByTheInstall(list string) {
	w.t.Helper()
	var listed struct {
		Grants []struct{ Kind, Path, Workflow, State string }
	}
	if err := json.Unmarshal([]byte(list), &listed); err != nil {
		w.t.Fatal(err, list)
	}
	home := filepath.Join(w.root, ".legatus")
	for tool, of := range map[string]struct {
		folder, program string
		workflows       []string
	}{
		"legatus": {"work", "lgs", []string{"assess", "build"}},
		"forma":   {"forma", "forma", []string{"catch-up", "extract", "intake", "onboard", "queue", "repair"}},
	} {
		for _, name := range of.workflows {
			for kind, path := range map[string]string{"folder": filepath.Join(home, of.folder), "program": filepath.Join(home, "bin", of.program)} {
				found := false
				for _, g := range listed.Grants {
					workflow, _, _ := strings.Cut(g.Workflow, "@")
					found = found || workflow == tool+"/"+name && g.Kind == kind && g.Path == path && g.State == "holds"
				}
				if !found {
					w.t.Errorf("no %s entry that holds for %s/%s at %s:\n%s", kind, tool, name, path, list)
				}
			}
		}
	}
}

// A new install has listed what its own workflows name of the machine, so the
// first build's questions are its own: the profile's and the build's. Neither
// the draft of a profile, the rehearsal nor the build asks to be allowed the
// program or the folder they run in.
func TestTheFirstBuildAsksForNoPermission(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Assess: map[string][]fakehost.Assess{"desk": {{
		Commands: []map[string]any{{"argv": []string{"test"}, "heavy": false, "timeout_seconds": 60}}, Why: "A stand-in."}}}})
	folder, repo := w.desk()
	if err := os.Remove(profile.Path(folder)); err != nil {
		t.Fatal(err)
	}
	installed := w.grantList()
	w.listedByTheInstall(installed)
	term := faketerm.Start(t, w.lgsIn(repo, "build"))
	term.Wait("there is no profile of desk yet")
	term.Wait("test: light, at most 1m0s")
	if said := flat(term.Text()); strings.Contains(said, "asks to be allowed") {
		t.Fatal(said)
	}
	approve(term)
	term.Wait("Approve to start")
	approve(term)
	finished(t, term, "Built: shelf.model")
	if said := flat(term.Text()); strings.Contains(said, "asks to be allowed") {
		t.Error(said)
	}
	if got := w.grantList(); got != installed {
		t.Errorf("the list grew:\n%s", got)
	}
}

// A workflow that is not of the release is asked about, though it names the
// folder and the program the install lists for its own.
func TestAWorkflowOfAPersonsOwnIsAskedAbout(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	installed := w.grantList()
	work, program := filepath.Join(w.root, ".legatus", "work"), filepath.Join(w.root, ".legatus", "bin", "lgs")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(w.root, "tidy")
	for name, content := range map[string]string{
		"bundle.json": `{"schema_version": 2, "name": "tidy", "version": 1, "entry": "main.lua",
 "lua_version": "5.5", "engine_version": "lua-5.5-v11", "purpose": "A workflow of a person's own.", "requires": [],
 "input_contract": {"schema_version": 1, "additional_properties": false, "required": {"lgs": "string", "work": "string"}},
 "output_contract": {"required": {}}, "authorized_principals": ["local"],
 "needs": [{"capability": "process.exec", "limits": {"worktree": {"from_input": "work"},
   "programs": [{"from_input": "lgs"}], "max_deadline_ms": 60000, "max_output_bytes": 4096}}],
 "pools": {}, "options": {}, "steps": [], "gates": [], "children": [], "effects": {"writes": [], "never": []}, "slots": []}`,
		"main.lua": "return function() return {} end\n",
	} {
		if err := os.MkdirAll(mine, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mine, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	input, err := json.Marshal(map[string]string{"work": work, "lgs": program})
	if err != nil {
		t.Fatal(err)
	}
	w.run(w.root, w.lgs, "centurion", "bundle", "install", mine)
	out := w.run(w.root, w.lgs, "centurion", "run", "start", "tidy", "--input", string(input))
	if !strings.Contains(out, "waits for your approval before its first step") {
		t.Fatal(out)
	}
	id, _, _ := strings.Cut(strings.TrimSpace(out), " ")
	// A held run keeps the daemon from stopping.
	t.Cleanup(func() { w.run(w.root, w.lgs, "centurion", "gate", "reject", id, "--reason", "the test is over") })
	asked := w.run(w.root, w.lgs, "centurion", "gate", "list", id)
	for _, want := range []string{"tidy@1", "asks to be allowed", work, program} {
		if !strings.Contains(asked, want) {
			t.Error("the question does not say", want, asked)
		}
	}
	if got := w.grantList(); got != installed {
		t.Errorf("the list changed:\n%s", got)
	}
}
