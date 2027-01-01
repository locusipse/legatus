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
	// Committed with the design, so that the folder is clean for a test that
	// looks: lgs itself leaves a profile uncommitted.
	w.profiled(folder, "desk", "two")
	w.commitDesign(folder)
	w.allowed("test", "sleep", "sh")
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
	// The footer: a long question is read a page at a time, its end not first.
	term.Wait("[r] reject")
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
	said, named, reviewing := 0, map[string]bool{}, false
	for _, line := range strings.Split(string(out), "\n") {
		_, models, ok := strings.Cut(line, "a model is working: ")
		if !ok {
			continue
		}
		said++
		// The commands that run beside the models follow on the same line.
		models, _, _ = strings.Cut(models, "; running: ")
		for _, model := range strings.Split(models, ", ") {
			if model == "the review (claude sonnet)" {
				reviewing = true
				continue
			}
			m := regexp.MustCompile(`^(shelf\.[a-e]) \(claude sonnet\)$`).FindStringSubmatch(model)
			if m == nil {
				t.Errorf("%q names no unit in %q", model, line)
				continue
			}
			named[m[1]] = true
		}
	}
	if !reviewing {
		t.Errorf("no line of its own for the review:\n%s", out)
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
	t.Parallel()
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
	term := w.begin(repo, "--max-cost", "1.30")
	approve(term)
	finished(t, term, "Build stopped at its cost limit")
	says(t, term, "Not built, for the cost limit: shelf.search, shelf.loans", "of at most 1.30")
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
	return w.apart(part{name: "model"}, part{name: "search", requires: "model"})
}

// apart is twoRepositories with these two units, the first in desk.
func (w *world) apart(first, second part) (repo, two string) {
	w.t.Helper()
	folder, repo := w.shelf(first, second)
	two = filepath.Join(w.root, "two")
	if err := os.Mkdir(two, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.run(two, "git", "init", "-q")
	w.run(two, "git", "commit", "-q", "--allow-empty", "-m", "start")
	w.forma(two, "project", "add", "--as", "two", "desk")
	w.profiled(folder, "two")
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

// reviews is how many turns of a reviewer the host was called for, by a
// wrapper around it that wrapReview writes.
func (w *world) reviews() int {
	data, _ := os.ReadFile(filepath.Join(w.root, "reviews"))
	return strings.Count(string(data), "x")
}

// wrapReview counts the reviewer's turns, and holds one while root/hold is
// there.
func (w *world) wrapReview() {
	w.t.Helper()
	host := filepath.Join(w.root, "claude")
	if err := os.Rename(host, host+".real"); err != nil {
		w.t.Fatal(err)
	}
	w.write("claude", "#!/bin/sh\nif [ \"$1\" = --version ]; then exec '"+host+".real' \"$@\"; fi\nprompt=$(cat)\n"+
		"case $prompt in *'task\":\"review\"'*) echo x >>'"+w.root+"/reviews'\n"+
		"if rm '"+w.root+"/hold' 2>/dev/null; then echo x >'"+w.root+"/held'; sleep 4; fi ;; esac\n"+
		"printf '%s' \"$prompt\" | '"+host+".real' \"$@\"\n")
	if err := os.Chmod(host, 0o755); err != nil {
		w.t.Fatal(err)
	}
}

// refsOf is every ref of a repository, with its commit.
func (w *world) refsOf(repo string) string {
	w.t.Helper()
	return w.run(repo, "git", "for-each-ref")
}

// A build's branch is reviewed as a whole: what blocks is said first, a quoted
// line of a spec is checked, and asking again says it without a run or a turn.
func TestABuildIsReviewed(t *testing.T) {
	finding := func(title string, blocking bool, quote string, units ...string) map[string]any {
		return map[string]any{"units": units, "blocking": blocking, "title": title, "detail": "It is so.",
			"evidence": []any{map[string]any{"file": "shelf.model.txt", "what": "its line"}}, "quote": quote}
	}
	w := newInstall(t, fakehost.Replies{Review: []fakehost.Review{
		{Read: []map[string]string{{"repository": "desk", "path": "shelf.model.txt"}, {"repository": "desk", "path": "../outside"}}},
		{Findings: []map[string]any{
			finding("Untidy", false, "", "shelf.model"),
			finding("No file", false, "`test -f shelf.model.txt` succeeds", "shelf.model"),
			finding("Apart", true, "", "shelf.model", "shelf.search"),
		}},
	}})
	_, repo := w.shelf(part{name: "model"}, part{name: "search", requires: "model"})
	w.wrapReview()
	term := w.begin(repo)
	says(t, term, "The review: typically", "at most 3.00; 1.00 USD is held back for it")
	approve(term)
	finished(t, term, "Built: shelf.model")
	said := []string{"Review: the branch is not ready to merge: 1 blocking finding.", "No file (the code of shelf.model breaks its spec)",
		"Apart (between units: shelf.model, shelf.search)", "Other findings:", "Untidy (about the design: shelf.model)"}
	says(t, term, said...)
	if at := flat(term.Text()); strings.Index(at, "Untidy") < strings.Index(at, "Apart") {
		t.Error("the blocking findings are not first:\n" + term.Text())
	}
	if w.reviews() != 2 {
		t.Fatal(w.reviews(), "turns of the reviewer")
	}
	// Nothing between units, or about the design, reaches a builder.
	if got := w.commits(repo); got != "shelf.search shelf.model" {
		t.Fatal(got)
	}
	refs, turns := w.refsOf(repo), w.turns()
	// What is between the units waits for the person, and is not asked again.
	out, err := w.lgsIn(repo, "build").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "open question: apart-") {
		t.Error(err, string(out))
	}
	if w.turns() != turns || w.refsOf(repo) != refs {
		t.Error("asking again called a model or wrote")
	}
	w.noWorktrees(repo)
}

// turns is how many model turns were taken.
func (w *world) turns() int {
	w.t.Helper()
	budgets, err := fakehost.Budgets(w.root)
	if err != nil {
		w.t.Fatal(err)
	}
	return len(budgets)
}

// A review that does not complete is no review, never one with no finding, and
// the next build does it alone.
func TestAReviewThatDoesNotComplete(t *testing.T) {
	t.Parallel()
	for name, review := range map[string]fakehost.Review{
		"lost":        {Fails: fakehost.FailsDies},
		"invalid":     {Fails: fakehost.FailsShape},
		"never stops": {Read: []map[string]string{{"repository": "desk", "path": "a"}, {"repository": "desk", "path": "b"}}},
	} {
		t.Run(name, func(t *testing.T) {
			replies := fakehost.Replies{Review: []fakehost.Review{review}}
			if name == "never stops" {
				replies.Review = []fakehost.Review{review, review}
			}
			w := newInstall(t, replies)
			_, repo := w.shelf(part{name: "model"})
			term := w.begin(repo)
			approve(term)
			finished(t, term, "Built, not reviewed.")
			says(t, term, "Built: shelf.model", "Not reviewed: ", "The branch is not ready to merge.", "Run lgs build again to review it, without checking out its branch first.")
			if strings.Contains(flat(term.Text()), "no blocking finding") {
				t.Error(term.Text())
			}
			term = w.begin(repo)
			says(t, term, "Review what is built of desk")
			decide(term, false, "")
			term.Exit()
		})
	}
}

// A build that ends at its cost limit before its review says so, and the next
// one does only the review.
func TestABuildWithNoMoneyForItsReview(t *testing.T) {
	// The unit's turn costs more than it was given, and eats into what was held
	// for the review.
	w := newInstall(t, fakehost.Replies{BuildUSD: 1.15})
	_, repo := w.shelf(part{name: "model"})
	term := w.begin(repo, "--max-cost", "1.2")
	approve(term)
	finished(t, term, "Built, not reviewed.")
	says(t, term, "Built: shelf.model", "Not reviewed: the cost limit is reached")
	refs := w.refsOf(repo)
	term = w.begin(repo)
	says(t, term, "Review what is built of desk", "The review: typically")
	approve(term)
	finished(t, term, "Reviewed what was built.")
	says(t, term, "Review: no blocking finding.", "Evals: 1 pass, 0 fail")
	if got := w.result(repo).Review; !got.Ready {
		t.Fatalf("%+v", got)
	}
	if w.refsOf(repo) != refs {
		t.Error("the review wrote a ref")
	}
	if out := w.run(repo, w.lgs, "build"); !strings.Contains(out, "their branch was reviewed") {
		t.Error(out)
	}
}

// Stopping a build in its review, or the daemon dying in it, loses no commit,
// and lgs build goes on with the review.
func TestAReviewThatIsCutShort(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"stopped", "the daemon dies"} {
		t.Run(how, func(t *testing.T) {
			w := newInstall(t, fakehost.Replies{})
			_, repo := w.shelf(part{name: "model"})
			w.wrapReview()
			term := w.begin(repo)
			w.arm()
			approve(term)
			w.held()
			if how == "stopped" {
				w.run(repo, w.lgs, "build", "--stop")
				term.Exit()
				term = w.begin(repo)
				says(t, term, "Review what is built of desk")
				approve(term)
				finished(t, term, "Reviewed what was built.")
			} else {
				w.killDaemon()
				finished(t, term, "Built: shelf.model")
			}
			says(t, term, "Review: no blocking finding.")
			if got := w.commits(repo); got != "shelf.model" {
				t.Fatal(got)
			}
			w.noWorktrees(repo)
		})
	}
}

// result is the result of the latest build's run, as Centurion keeps it.
func (w *world) result(repo string) (out struct {
	State   string            `json:"state"`
	Waiting []json.RawMessage `json:"waiting"`
	Review  struct {
		Reviewed bool     `json:"reviewed"`
		Ready    bool     `json:"ready"`
		Why      string   `json:"why"`
		NotShown []string `json:"not_shown"`
	} `json:"review"`
	Rounds []struct {
		Fixed     []struct{ Unit, Commit string } `json:"fixed"`
		NotFixed  []struct{ Unit, Why string }    `json:"not_fixed"`
		Requiring []struct{ Unit, Did string }    `json:"requiring"`
	} `json:"rounds"`
}) {
	w.t.Helper()
	var runs []struct {
		ID     string `json:"id"`
		Root   string `json:"root_run_id"`
		Result struct {
			Result json.RawMessage `json:"result"`
		} `json:"result"`
		Created time.Time `json:"created_at"`
	}
	listed := w.run(repo, w.lgs, "centurion", "--database", filepath.Join(w.root, ".legatus", "centurion", "data", "centurion.db"), "--json", "run", "list", "--all")
	if err := json.Unmarshal([]byte(listed), &runs); err != nil {
		w.t.Fatal(err, listed)
	}
	var latest time.Time
	for _, r := range runs {
		if r.Root == r.ID && strings.Contains(string(r.Result.Result), `"review"`) && r.Created.After(latest) {
			latest = r.Created
			if err := json.Unmarshal(r.Result.Result, &out); err != nil {
				w.t.Fatal(err)
			}
		}
	}
	if latest.IsZero() {
		w.t.Fatal("no result of a build in", listed)
	}
	return out
}

// A branch whose final code fails an eval is reviewed and not ready, and asking
// again says the same without paying again.
func TestAFailingEvalKeepsABranchFromBeingReady(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(part{name: "model", command: "test ! -e shelf.search.txt"}, part{name: "search", requires: "model"})
	w.wrapReview()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "no blocking finding in what it was shown, but the branch is not ready to merge: an eval does not pass on the final code")
	if got := w.result(repo).Review; !got.Reviewed || got.Ready || !strings.Contains(got.Why, "an eval does not pass") {
		t.Fatalf("%+v", got)
	}
	// Asking again checks the evals again, after its question, and pays nothing.
	turns := w.turns()
	term = w.begin(repo)
	says(t, term, "Check the evals of desk again", "test ! -e shelf.search.txt", "No model is called, and nothing is paid.")
	approve(term)
	finished(t, term, "The recorded review stands.")
	says(t, term, "an eval does not pass on the final code")
	if w.turns() != turns {
		t.Error("asking again called a model")
	}
}

// A verdict that an eval failed for the machine's sake does not stick: the
// evals are checked again with no reviewer, and the verdict follows.
func TestAnEvalThatFailedForTheMachine(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(
		part{name: "model", command: "test ! -e shelf.search.txt -o -e " + w.root + "/tool"},
		part{name: "search", requires: "model"})
	w.wrapReview()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "an eval does not pass on the final code")
	w.write("tool", "")
	turns := w.turns()
	term = w.begin(repo)
	approve(term)
	finished(t, term, "The recorded review stands.")
	says(t, term, "Review: no blocking finding.", "0 fail")
	if got := w.result(repo).Review; !got.Ready || w.turns() != turns {
		t.Fatalf("%+v", got)
	}
	if out := w.run(repo, w.lgs, "build"); !strings.Contains(out, "their branch was reviewed") || !strings.Contains(out, "Review: no blocking finding.") {
		t.Error(out)
	}
}

// Findings given by a last turn that asked for more are kept, and the branch is
// not ready for what that turn never saw.
func TestTheFindingsOfALastTurnThatAsksForMore(t *testing.T) {
	var turns []fakehost.Review
	var read []map[string]string
	for _, path := range []string{"a", "b", "c", "d"} {
		read = append(read, map[string]string{"repository": "desk", "path": path})
		turns = append(turns, fakehost.Review{Read: read, Findings: []map[string]any{{"units": []string{"shelf.model"}, "blocking": false,
			"title": "Said at the end", "detail": "d", "evidence": []any{}, "quote": ""}}})
	}
	w := newInstall(t, fakehost.Replies{Review: turns})
	_, repo := w.shelf(part{name: "model"})
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "Said at the end", "The review was not shown: desk: d")
	if got := w.result(repo).Review; !got.Reviewed || got.Ready {
		t.Fatalf("%+v", got)
	}
}

// The units are given the limit less what is held back for the review.
func TestTheUnitsLeaveTheReviewItsMoney(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(part{name: "model"})
	term := w.begin(repo, "--max-cost", "1.3")
	approve(term)
	finished(t, term, "Built: shelf.model")
	budgets, err := fakehost.Budgets(w.root)
	if err != nil || len(budgets) < 2 || budgets[0] != "0.3" {
		t.Fatal(budgets, err)
	}
}

// A low limit builds fewer units and leaves the review its money; the next run
// builds the rest.
func TestALowLimitBuildsFewerUnits(t *testing.T) {
	w := newInstall(t, fakehost.Replies{BuildUSD: 0.02})
	_, repo := w.shelf(part{name: "a"}, part{name: "b"}, part{name: "c"})
	// 0.10 is left for three units: two turns of 0.05.
	term := w.begin(repo, "--max-cost", "1.10")
	approve(term)
	finished(t, term, "Build stopped at its cost limit")
	says(t, term, "Built: shelf.a (", ", shelf.b (", "Not built, for the cost limit: shelf.c")
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.c")
	says(t, term, "Review: no blocking finding.")
}

// A review is not started with less than it typically costs.
func TestAReviewIsNotStartedWithTooLittle(t *testing.T) {
	w := newInstall(t, fakehost.Replies{BuildUSD: 1.15})
	_, repo := w.shelf(part{name: "model"})
	w.wrapReview()
	term := w.begin(repo, "--max-cost", "1.2")
	approve(term)
	finished(t, term, "Built, not reviewed.")
	says(t, term, "Not reviewed: the cost limit is reached")
	// The question of the review alone warns, and its run calls no model.
	term = w.begin(repo, "--max-cost", "0.05")
	says(t, term, "at most 0.05", "over the limit, so there would be no review")
	approve(term)
	finished(t, term, "Built, not reviewed.")
	says(t, term, "Not reviewed: the cost limit is reached")
	if w.reviews() != 0 {
		t.Fatal(w.reviews(), "turns of the reviewer")
	}
}

// A review stays recorded when a later lgs brings a newer version of its
// bundle: installing one retires none.
func TestAReviewOfAnOlderBundleStillCounts(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(part{name: "model"})
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	var manifest string
	err := filepath.WalkDir(filepath.Join(w.root, ".legatus"), func(path string, _ os.DirEntry, err error) error {
		if strings.HasSuffix(path, filepath.Join("workflows", "review", "bundle.json")) {
			manifest = path
		}
		return err
	})
	data, rerr := os.ReadFile(manifest)
	if err != nil || rerr != nil {
		t.Fatal(manifest, err, rerr)
	}
	newer := strings.Replace(string(data), `"version": 5,`, `"version": 6,`, 1)
	if newer == string(data) {
		t.Fatal(string(data))
	}
	if err := os.WriteFile(manifest, []byte(newer), 0o644); err != nil {
		t.Fatal(err)
	}
	w.run(repo, w.lgs, "centurion", "workflow", "install", "legatus/review")
	if out := w.run(repo, w.lgs, "build"); !strings.Contains(out, "their branch was reviewed") {
		t.Error(out)
	}
}

// A commit of the person's that breaks an eval is found by the next lgs build,
// whose question lists the commands it runs before the review.
func TestACommitAfterTheReviewThatBreaksAnEval(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(part{name: "model", command: "test ! -e broken.txt"})
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "Review: no blocking finding.")
	worktree := filepath.Join(w.root, "person")
	w.run(repo, "git", "worktree", "add", "-q", worktree, "forma/build-1")
	w.write("person/broken.txt", "x\n")
	w.run(worktree, "git", "add", "broken.txt")
	w.run(worktree, "git", "commit", "-q", "-m", "by hand")
	w.run(repo, "git", "worktree", "remove", worktree)
	refs := w.refsOf(repo)
	term = w.begin(repo)
	says(t, term, "Review what is built of desk", "test ! -e broken.txt", "run on this machine as you")
	approve(term)
	finished(t, term, "Reviewed what was built.")
	says(t, term, "the branch is not ready to merge: an eval does not pass on the final code", "1 fail")
	if got := w.result(repo).Review; !got.Reviewed || got.Ready {
		t.Fatalf("%+v", got)
	}
	if w.refsOf(repo) != refs {
		t.Error("the review wrote a ref")
	}
	w.noWorktrees(repo)
}

// Nothing is reviewed, and nothing paid for it, while the results of the evals
// are not recorded: the next lgs build records them and reviews.
func TestNoReviewWhileTheResultsAreNotRecorded(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(part{name: "model"})
	w.wrapReview()
	w.write("hook-forma", "if [ \"$1\" = results ] && [ \"$2\" != -h ] && [ -f '"+w.root+"/broken' ]; then echo 'forma broke' >&2; exit 1; fi\n")
	w.write("broken", "")
	// A full build, then a review alone.
	for _, want := range []string{"Built: shelf.model", "Built, not reviewed. Nothing was built now."} {
		term := w.begin(repo)
		approve(term)
		finished(t, term, want)
		says(t, term, "The results were not recorded", "forma broke", "Not reviewed: the results of the evals were not recorded")
		if got := w.result(repo).Review; got.Reviewed || got.Ready || w.reviews() != 0 {
			t.Fatalf("%d turns, %+v", w.reviews(), got)
		}
	}
	if err := os.Remove(filepath.Join(w.root, "broken")); err != nil {
		t.Fatal(err)
	}
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Reviewed what was built.")
	says(t, term, "Review: no blocking finding.", "1 pass")
	if got := w.result(repo).Review; !got.Ready || w.reviews() == 0 {
		t.Fatalf("%d turns, %+v", w.reviews(), got)
	}
}
