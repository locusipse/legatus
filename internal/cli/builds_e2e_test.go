//go:build darwin || linux

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/faketerm"
)

// A part is a unit of the system "shelf" that a test builds.
type part struct {
	name     string
	requires string // another part, or ""
	command  string // of its eval; "" is that its file is there
}

func partID(at int) string { return fmt.Sprintf("LIB-00000000-0000-7000-8000-%012d", 100+at) }

// shelf makes the project "desk" of one repository with these units, and returns
// its folder and the repository.
func (w *world) shelf(parts ...part) (folder, repo string) {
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
	w.node(folder, deskSystem, "system", "shelf", filepath.Base(products[0]),
		map[string]any{"intent": "It is a shelf.", "invariants": []string{"A book is never lost."}})
	ids := map[string]string{}
	for at, p := range parts {
		ids[p.name] = partID(at)
		command := p.command
		if command == "" {
			command = "test -f shelf." + p.name + ".txt"
		}
		more := map[string]any{"intent": "It is " + p.name + ".", "pattern": map[string]any{"name": "plain", "version": "1"},
			"exposes": []any{map[string]any{"names": []string{p.name}}}, "invariants": []string{"`" + command + "` succeeds"}}
		if p.requires != "" {
			more["requires"] = []any{map[string]any{"node": ids[p.requires], "uses": []any{map[string]any{"name": p.requires}}}}
		}
		w.node(folder, ids[p.name], "library", p.name, deskSystem, more)
	}
	w.commitDesign(folder)
	return folder, repo
}

func (w *world) commitDesign(folder string) {
	w.t.Helper()
	w.forma(folder, "fmt", folder)
	w.forma(folder, "spec", folder)
	w.run(folder, "git", "add", "--all")
	w.run(folder, "git", "commit", "-q", "-m", "the graph")
}

// hooked writes a script that a program runs while root/hold is there: once, it
// marks root/held and waits.
func (w *world) hold(script, when string) {
	w.t.Helper()
	w.write(script, "if "+when+" rm '"+w.root+"/hold' 2>/dev/null; then echo x >'"+w.root+"/held'; sleep 4; fi\n")
}

func (w *world) arm() {
	w.t.Helper()
	os.Remove(filepath.Join(w.root, "held"))
	w.write("hold", "")
}

func (w *world) held() {
	w.t.Helper()
	for end := time.Now().Add(2 * time.Minute); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(w.root, "held")); err == nil {
			return
		} else if time.Now().After(end) {
			w.t.Fatal("never held")
		}
	}
}

// begin starts a build in repo and waits for its question.
func (w *world) begin(repo string, args ...string) *faketerm.Terminal {
	w.t.Helper()
	term := faketerm.Start(w.t, w.lgsIn(repo, append([]string{"build"}, args...)...))
	term.Wait("Approve to start")
	return term
}

// commits is the units committed in a repository, the latest first.
func (w *world) commits(repo string) string {
	w.t.Helper()
	var units []string
	for _, line := range strings.Split(w.run(repo, "git", "log", "--all", "--format=%s"), "\n") {
		if unit, ok := strings.CutPrefix(line, "Build: "); ok {
			units = append(units, unit)
		}
	}
	return strings.Join(units, " ")
}

func (w *world) noWorktrees(repo string) {
	w.t.Helper()
	if list := w.run(repo, "git", "worktree", "list"); strings.Count(list, "\n") != 1 {
		w.t.Error("worktrees are left:\n" + list)
	}
}

func says(t *testing.T, term *faketerm.Terminal, texts ...string) {
	t.Helper()
	for _, want := range texts {
		if !strings.Contains(flat(term.Text()), want) {
			t.Errorf("no %q in\n%s", want, term.Text())
		}
	}
}

// One unit fails beside one that passes, and what requires the failed one is not
// built.
func TestAUnitFailsBesideOneThatPasses(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Build: map[string]map[string]string{"shelf.model": {"wrong.txt": "x\n"}}})
	_, repo := w.shelf(part{name: "model"}, part{name: "clock"}, part{name: "search", requires: "model"})
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.clock")
	says(t, term, "Failed: shelf.model", "Not built: shelf.search, which requires shelf.model")
	if got := w.commits(repo); got != "shelf.clock" {
		t.Fatal(got)
	}
	w.noWorktrees(repo)
}

// A step that errors in a run of several units ends its own unit alone.
func TestAStepThatErrorsInAGroup(t *testing.T) {
	w := newInstall(t, fakehost.Replies{}, "-ldflags", "-X github.com/locusipse/legatus/internal/build.groupLimit=4")
	_, repo := w.shelf(part{name: "a"}, part{name: "b"}, part{name: "c"}, part{name: "d"}, part{name: "e", requires: "a"})
	w.write("hook-forma", "if [ $# = 4 ] && [ \"$1 $2 $3\" = 'units --spec shelf.b' ]; then echo 'forma broke' >&2; exit 1; fi\n")
	term := w.begin(repo)
	says(t, term, "5 units in 2 stages")
	approve(term)
	finished(t, term, "Failed: shelf.b: the step look failed")
	says(t, term, "forma broke")
	for _, unit := range []string{"shelf.a", "shelf.c", "shelf.d", "shelf.e"} {
		if !strings.Contains(w.commits(repo), unit) {
			t.Error("not committed:", unit, w.commits(repo))
		}
		if strings.Contains(flat(term.Text()), "Failed: "+unit) {
			t.Error("reported as failed:", unit)
		}
	}
	w.noWorktrees(repo)
}

// The plain lines of a build name the unit of every model at work, also where a
// run builds several units one after another.
func TestTheProgressOfABuildNamesItsUnits(t *testing.T) {
	w := newInstall(t, fakehost.Replies{BuildMS: 4000},
		"-ldflags", "-X github.com/locusipse/legatus/internal/build.groupLimit=4")
	_, repo := w.shelf(part{name: "a"}, part{name: "b"}, part{name: "c"}, part{name: "d"}, part{name: "e", requires: "a"})
	term := w.begin(repo)
	says(t, term, "5 units in 2 stages")
	approve(term)
	// A second lgs build joins the run, and writes lines: it is on no terminal.
	out, err := w.lgsIn(repo, "build").CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	finished(t, term, "Built: ")
	said, named := 0, map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		_, models, ok := strings.Cut(line, "a model is working: ")
		if !ok {
			continue
		}
		said++
		for _, model := range strings.Split(models, ", ") {
			m := regexp.MustCompile(`^(shelf\.[a-e]) \(claude sonnet\)$`).FindStringSubmatch(model)
			if m == nil {
				t.Errorf("%q names no unit in %q", model, line)
				continue
			}
			named[m[1]] = true
		}
	}
	if said == 0 || len(named) != 5 {
		t.Errorf("%d lines name %v:\n%s", said, named, out)
	}
}

// Stopping a build that runs a command keeps what it committed, and the next
// build goes on from it.
func TestStoppingARunningBuild(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(part{name: "model"}, part{name: "search", requires: "model", command: "sh " + w.root + "/eval.sh"})
	w.write("eval.sh", "")
	w.hold("eval.sh", "")
	w.arm()
	term := w.begin(repo)
	approve(term)
	w.held()
	if out := w.run(repo, w.lgs, "build", "--stop"); !strings.Contains(out, "what it committed stays") {
		t.Fatal(out)
	}
	term.Exit()
	if got := w.commits(repo); got != "shelf.model" {
		t.Fatal(got)
	}
	w.noWorktrees(repo)
	term = w.begin(repo)
	says(t, term, "Build 1 unit of desk", "1 built and current", "forma/build-2")
	approve(term)
	finished(t, term, "Built: shelf.search")
	if got := w.commits(repo); got != "shelf.search shelf.model" {
		t.Fatal(got, "\n", term.Text())
	}
}

// The daemon dies in a turn, in an eval's command, while a unit is committed and
// in the rehearsal: the build goes on, and commits each unit once.
func TestADaemonThatDiesDuringABuild(t *testing.T) {
	for name, at := range map[string]struct {
		hook, when string
		rehearsal  bool
	}{
		"in a turn":        {hook: "turn"},
		"in an eval":       {hook: "eval.sh"},
		"in a commit":      {hook: "hook-forma", when: `[ "$1 $2" = 'units --at' ] &&`},
		"in the rehearsal": {hook: "hook-centurion", when: `[ "$1 $2" = '--daemon never' ] &&`, rehearsal: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newInstall(t, fakehost.Replies{})
			_, repo := w.shelf(part{name: "model", command: "sh " + w.root + "/eval.sh"})
			w.write("eval.sh", "")
			if at.hook == "turn" {
				host := filepath.Join(w.root, "claude")
				if err := os.Rename(host, host+".real"); err != nil {
					t.Fatal(err)
				}
				w.write("claude", "#!/bin/sh\nif [ \"$1\" != --version ] && rm '"+w.root+"/hold' 2>/dev/null; then echo x >'"+w.root+
					"/held'; sleep 4; fi\nexec '"+host+".real' \"$@\"\n")
				if err := os.Chmod(host, 0o755); err != nil {
					t.Fatal(err)
				}
			} else {
				w.hold(at.hook, at.when)
			}
			var term *faketerm.Terminal
			if at.rehearsal {
				w.arm()
				term = faketerm.Start(t, w.lgsIn(repo, "build"))
			} else {
				term = w.begin(repo)
				w.arm()
				approve(term)
			}
			w.held()
			w.killDaemon()
			if at.rehearsal {
				term.Wait("Approve to start")
				approve(term)
			}
			finished(t, term, "Built: shelf.model")
			if got := w.commits(repo); got != "shelf.model" {
				t.Fatal(got)
			}
		})
	}
}

// A build ends at its cost limit, says what was left, and the next one builds
// it.
func TestABuildStopsAtItsCostLimit(t *testing.T) {
	w := newInstall(t, fakehost.Replies{BuildUSD: 0.14})
	_, repo := w.shelf(part{name: "model"}, part{name: "search", requires: "model"}, part{name: "loans", requires: "search"})
	// The money runs out on search, whose judge gets no turn, and before loans.
	term := w.begin(repo, "--max-cost", "0.30")
	approve(term)
	finished(t, term, "Build stopped at its cost limit")
	says(t, term, "Not built, for the cost limit: shelf.search, shelf.loans", "of at most 0.30")
	if strings.Contains(flat(term.Text()), "Failed:") {
		t.Error("a unit the money ran out on is said to have failed:\n" + term.Text())
	}
	if got := w.commits(repo); got != "shelf.model" {
		t.Fatal(got, "\n", term.Text())
	}
	w.noWorktrees(repo)
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.search")
	says(t, term, "shelf.loans (")
}

// A feature of two repositories is built, each unit on its repository's branch.
func TestABuildOfTwoRepositories(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	repo, two := w.twoRepositories()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "Look: branch forma/build-1 of desk", "Look: branch forma/build-1 of two")
	if a, b := w.commits(repo), w.commits(two); a != "shelf.model" || b != "shelf.search" {
		t.Fatal(a, "|", b)
	}
	w.noWorktrees(repo)
	w.noWorktrees(two)
}

// What changes while a build is at its question stops it before a model is
// called.
func TestWhatChangesAtTheQuestion(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	folder, repo := w.shelf(part{name: "model"})
	refused := func(term *faketerm.Terminal, want string) {
		t.Helper()
		approve(term)
		if code := term.Exit(); code != ExitFailed || !strings.Contains(flat(term.Text()), want) {
			t.Fatalf("exit %d, want %q in\n%s", code, want, term.Text())
		}
		if turns, err := fakehost.Budgets(w.root); err != nil || len(turns) != 0 || w.commits(repo) != "" {
			t.Fatal(turns, err, w.commits(repo))
		}
	}
	term := w.begin(repo)
	w.write("desk/untracked", "x\n")
	refused(term, "changes that are not committed")
	if err := os.Remove(filepath.Join(repo, "untracked")); err != nil {
		t.Fatal(err)
	}
	term = w.begin(repo)
	w.node(folder, partID(0), "library", "model", deskSystem, map[string]any{"intent": "It is another model.",
		"pattern": map[string]any{"name": "plain", "version": "1"}, "exposes": []any{map[string]any{"names": []string{"model"}}},
		"invariants": []string{"`test -f shelf.model.txt` succeeds"}})
	w.commitDesign(folder)
	refused(term, "the design changed")
}

// A unit whose commit step fails after it committed is listed as built, and
// what requires it says why it was not built.
func TestAUnitCommittedThoughItsRunDidNotSaySo(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(part{name: "model"}, part{name: "search", requires: "model"})
	// lgs commits, and the step then says that it failed.
	program := w.lgs + ".real"
	if err := os.Rename(w.lgs, program); err != nil {
		t.Fatal(err)
	}
	w.write(strings.TrimPrefix(w.lgs, w.root), "#!/bin/sh\nif [ \"$1 $2\" = 'step build-commit' ] && rm '"+w.root+
		"/fail' 2>/dev/null; then '"+program+"' \"$@\"; echo 'lost after the commit' >&2; exit 1; fi\nexec '"+program+"' \"$@\"\n")
	if err := os.Chmod(w.lgs, 0o755); err != nil {
		t.Fatal(err)
	}
	// Uninstall is of the program that was installed.
	t.Cleanup(func() {
		if err := os.Rename(program, w.lgs); err != nil {
			t.Error(err)
		}
	})
	w.write("fail", "")
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "shelf.model was committed, though its build did not end well", "lost after the commit",
		"Not built: shelf.search, which requires shelf.model: that was not known to be committed in time")
	if strings.Contains(flat(term.Text()), "Failed:") || w.commits(repo) != "shelf.model" {
		t.Fatal(w.commits(repo), "\n", term.Text())
	}
}

// What the builder could not write is said, and a repository that gets no
// commit is not named as one to look at.
func TestWhatABuildOfTwoRepositoriesLeaves(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Build: map[string]map[string]string{
		"shelf.model":  {"shelf.model.txt": "m\n", ".git/config": "no\n"},
		"shelf.search": {"wrong.txt": "x\n"},
	}})
	repo, two := w.twoRepositories()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "committed without what its builder could not write", ".git/config",
		"Look: branch forma/build-1 of desk", "Failed: shelf.search")
	if strings.Contains(flat(term.Text()), "forma/build-1 of two") || w.commits(two) != "" {
		t.Fatal(w.commits(two), "\n", term.Text())
	}
	w.noWorktrees(repo)
	w.noWorktrees(two)
}

// twoRepositories makes the project "desk" with a unit model in the repository
// desk, and search, which requires it, in the repository two.
func (w *world) twoRepositories() (repo, two string) {
	w.t.Helper()
	folder, repo := w.shelf(part{name: "model"}, part{name: "search", requires: "model"})
	two = filepath.Join(w.root, "two")
	if err := os.Mkdir(two, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.run(two, "git", "init", "-q")
	w.run(two, "git", "commit", "-q", "--allow-empty", "-m", "start")
	w.forma(two, "project", "add", "--as", "two", "desk")
	places, err := json.Marshal(map[string]any{"forma": "placement", "version": 1, "places": []map[string]string{
		{"node": partID(0), "repository": "desk", "path": "model", "language": "go"},
		{"node": partID(1), "repository": "two", "path": "search", "language": "go"},
	}})
	if err != nil {
		w.t.Fatal(err)
	}
	w.write(strings.TrimPrefix(folder, w.root)+"/graph/placement.json", string(places))
	w.commitDesign(folder)
	return repo, two
}
