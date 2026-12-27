//go:build darwin || linux

package build

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakeforma"
)

// settle is what a review says of findings, and of what was not shown.
func (b *bench) settle(scope []any, more map[string]any) (answer map[string]any, said string) {
	b.t.Helper()
	input := map[string]any{"scope": scope, "findings": []any{}, "recorded_tips": b.tips}
	for k, v := range more {
		input[k] = v
	}
	answer = b.review("settle", input)
	var lines []string
	for _, l := range answer["lines"].([]any) {
		lines = append(lines, l.(string))
	}
	return answer, strings.Join(lines, "\n")
}

// record is the last step of a build, whose commits the review is told.
func (b *bench) record() {
	b.t.Helper()
	b.tips = b.step("record", "", map[string]any{"results": []any{}})["tips"]
}

// raw is the bytes that review-look answers with, and the task in them.
func (b *bench) raw(scope []any, read ...ref) (int, map[string]any) {
	b.t.Helper()
	data, err := json.Marshal(map[string]any{"project": "PRJ-app", "graph": b.graph, "branch": b.branch, "scope": scope, "read": read})
	if err != nil {
		b.t.Fatal(err)
	}
	var out strings.Builder
	if err := b.tools.Step(b.t.Context(), "review-look", strings.NewReader(string(data)), &out); err != nil {
		b.t.Fatal(err)
	}
	var answer struct{ Task string }
	var task map[string]any
	if json.Unmarshal([]byte(out.String()), &answer) != nil || json.Unmarshal([]byte(answer.Task), &task) != nil {
		b.t.Fatalf("%.300s", out.String())
	}
	return out.Len(), task
}

// stepLimit is what the bundle lets a step of the review answer.
func stepLimit(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile("../../workflows/review/bundle.json")
	if err != nil {
		t.Fatal(err)
	}
	var bundle struct {
		Grants []struct {
			Limits struct {
				Max int `json:"max_output_bytes"`
			}
		}
	}
	if json.Unmarshal(data, &bundle) != nil || bundle.Grants[0].Limits.Max == 0 {
		t.Fatal("no limit")
	}
	return bundle.Grants[0].Limits.Max
}

// A branch is ready only when nothing blocks, no eval fails on the final code
// and nothing was left unseen.
func TestWhatKeepsABranchFromBeingReady(t *testing.T) {
	t.Parallel()
	t.Run("a failing eval", func(t *testing.T) {
		b := newBench(t)
		b.unit("model").Evals[0] = command(modelID+":invariant:1", "test ! -e search.txt")
		b.save()
		b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
		b.plan("")
		b.built("search", map[string]string{"search.txt": "s\n"}, searchVerdicts)
		b.record()
		got, said := b.settle(b.review("scope", nil)["scope"].([]any), nil)
		if got["ready"] != false || !strings.HasPrefix(said, "Review: no blocking finding in what it was shown, but the branch is not ready to merge: ") ||
			!strings.Contains(said, "an eval does not pass on the final code") || !strings.Contains(said, modelID+":invariant:1") ||
			!strings.Contains(got["why"].(string), "an eval does not pass") {
			t.Fatal(got["ready"], got["why"], said)
		}
	})
	t.Run("what was not shown", func(t *testing.T) {
		b := newBench(t)
		large := strings.Repeat("a line of the file\n", 2000) // 38 KB
		scope := b.reviewed(map[string]string{"model.txt": "m\n", "a.txt": large, "b.txt": large, "c.txt": large}, nil)
		b.record()
		got, said := b.settle(scope, nil)
		if got["ready"] != false || !strings.Contains(said, "no blocking finding in what it was shown") || !strings.Contains(said, "desk: c.txt") ||
			!strings.Contains(got["why"].(string), "not shown") {
			t.Fatal(got["ready"], got["why"], said)
		}
		got, said = b.settle(scope, map[string]any{"read": []ref{{"desk", "c.txt"}}})
		if got["ready"] != true || got["why"] != "" || !strings.HasPrefix(said, "Review: no blocking finding.") {
			t.Fatal(got["ready"], got["why"], said)
		}
		// What a last turn asked for was never opened.
		got, said = b.settle(scope, map[string]any{"read": []ref{{"desk", "c.txt"}}, "unopened": []ref{{"desk", "model.txt"}}})
		if got["ready"] != false || !strings.Contains(said, "The review was not shown: desk: model.txt") {
			t.Fatal(got["ready"], said)
		}
		got, said = b.settle(scope, map[string]any{"read": []ref{{"desk", "c.txt"}}, "unrecorded": "forma broke"})
		if got["ready"] != false || !strings.Contains(said, "the results of the evals were not recorded") {
			t.Fatal(got["ready"], said)
		}
	})
}

// A submodule that moved is named, whatever the repository says to ignore.
func TestAMovedSubmoduleIsNotLeftOut(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	head := gitIn(t, b.code, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(b.code, ".gitmodules"), []byte("[submodule \"s\"]\n\tpath = s\n\turl = ./s\n\tignore = all\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, b.code, "add", ".gitmodules")
	gitIn(t, b.code, "update-index", "--add", "--cacheinfo", "160000,"+head+",s")
	gitIn(t, b.code, "commit", "-qm", "sub")
	if err := os.Mkdir(filepath.Join(b.code, "s"), 0o755); err != nil {
		t.Fatal(err)
	}
	b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	b.onTop(func(git func(...string) string) {
		git("update-index", "--cacheinfo", "160000,"+git("rev-parse", "HEAD")+",s")
	})
	task := b.look(b.review("scope", nil)["scope"].([]any))
	if r := task.Repositories[0]; !strings.Contains(strings.Join(r.Changed, " "), "s") || !strings.Contains(r.Diff, "Subproject commit") {
		t.Fatalf("%v\n%s", r.Changed, r.Diff)
	}
}

// onTop adds a commit to the build's branch, of what change puts in an index of
// its own.
func (b *bench) onTop(change func(git func(args ...string) string)) {
	b.t.Helper()
	git := func(args ...string) string {
		b.t.Helper()
		cmd := exec.Command("git", append([]string{"-C", b.code}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+filepath.Join(b.root, "index"))
		out, err := cmd.Output()
		if err != nil {
			b.t.Fatal(args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("read-tree", b.branch)
	change(git)
	git("update-ref", "refs/heads/"+b.branch, git("commit-tree", git("write-tree"), "-p", b.branch, "-m", "on top"))
}

// A step never answers more than its bundle takes: evals have their room, the
// failed ones first, and what escaping makes too large is left out and named.
func TestATaskFitsWhatAStepMayAnswer(t *testing.T) {
	t.Parallel()
	limit := stepLimit(t)
	t.Run("many evals", func(t *testing.T) {
		b := newBench(t)
		text := strings.Repeat("the text of a line ", 40)
		for i := range 1200 {
			e := judge(fmt.Sprintf("%s:invariant:%d", modelID, i+2))
			e.Text = text
			b.unit("model").Evals = append(b.unit("model").Evals, e)
		}
		b.save()
		b.plan("model")
		worktree := b.step("prepare", "model")["worktree"].(string)
		if err := os.WriteFile(filepath.Join(worktree, "model.txt"), []byte("m\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, worktree, "add", "-A")
		tree := gitIn(t, worktree, "write-tree")
		commit := gitIn(t, b.code, "commit-tree", tree, "-p", b.base, "-m", "Build: model\n\nForma-Unit: "+modelID+"\nForma-Key: k1\nForma-Tree: "+tree)
		gitIn(t, b.code, "update-ref", "refs/heads/"+b.branch, commit)
		last := modelID + ":invariant:1201"
		loaded, _ := json.Marshal(Loaded{Forma: "results", Version: 1, Graph: "g1", Runner: buildRunner, Results: []Result{{ID: last, Status: StatusFail}}})
		if err := os.WriteFile(fakeforma.ResultsFile(b.file), loaded, 0o600); err != nil {
			t.Fatal(err)
		}
		scope := b.review("scope", nil)["scope"].([]any)
		n, task := b.raw(scope)
		out, _ := json.Marshal(task["evals_left_out"])
		evals, _ := json.Marshal(task["units"].([]any)[0].(map[string]any)["evals"])
		if n > limit || len(evals) > 120000 || len(task["evals_left_out"].([]any)) == 0 || !strings.Contains(string(evals), last) || strings.Contains(string(out), last+`"`) {
			t.Fatal(n, len(evals), string(out[:min(len(out), 200)]))
		}
		got, said := b.settle(scope, nil)
		if got["ready"] != false || !strings.Contains(said, "the eval "+modelID) {
			t.Fatal(got["ready"], said[:min(len(said), 600)])
		}
	})
	t.Run("control characters", func(t *testing.T) {
		b := newBench(t)
		large := strings.Repeat("\x01", 39000)
		scope := b.reviewed(map[string]string{"model.txt": "m\n", "a.txt": strings.Repeat("\x01", 90000), "b.txt": large, "c.txt": large}, nil)
		read := []ref{{"desk", "b.txt"}, {"desk", "c.txt"}}
		if n, _ := b.raw(scope, read...); n > limit {
			t.Fatal(n)
		}
		if got, said := b.settle(scope, map[string]any{"read": read}); got["ready"] != false || !strings.Contains(said, "desk: ") {
			t.Fatal(said)
		}
	})
}

// The count of the blocking findings is of all of them, and what is listed
// stays under what a step may answer.
func TestEveryBlockingFindingIsCounted(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	scope := b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	var findings []any
	for range 45 {
		long := strings.Repeat("\"", 1500)
		findings = append(findings, map[string]any{"units": []string{"model"}, "blocking": true, "title": "t", "detail": long,
			"evidence": []any{}, "quote": long})
	}
	_, said := b.settle(scope, map[string]any{"findings": findings})
	if !strings.HasPrefix(said, "Review: the branch is not ready to merge: 45 blocking findings") || !strings.Contains(said, "5 more findings are not listed") {
		t.Fatal(said[:300])
	}
}

// Code on the branch of a unit that the design dropped is told to the reviewer
// and in the result.
func TestUnitsTheDesignNoLongerHas(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	b.plan("")
	b.built("search", map[string]string{"search.txt": "s\n"}, searchVerdicts)
	b.d.Units = b.d.Units[:1]
	b.d.Nodes = map[string][]string{"model": {"model"}}
	b.graph, b.d.Graph = "g2", "g2"
	b.save()
	scope := b.review("scope", nil)["scope"].([]any)
	_, task := b.raw(scope)
	gone, _ := json.Marshal(task["units_gone"])
	_, said := b.settle(scope, nil)
	if string(gone) != `[{"repository":"desk","unit":"search"}]` || !strings.Contains(said, "no longer has") || !strings.Contains(said, "search (desk)") {
		t.Fatal(string(gone), said)
	}
}

// A link's target is not read when it is too large to be a path, and what a
// replaced object says of the history is not believed.
func TestReadingABranchSafely(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	b.onTop(func(git func(...string) string) {
		long := filepath.Join(b.root, "long")
		if err := os.WriteFile(long, []byte(strings.Repeat("a/", 10000)), 0o600); err != nil {
			t.Fatal(err)
		}
		git("update-index", "--add", "--cacheinfo", "120000,"+git("hash-object", "-w", long)+",link")
	})
	scope := b.review("scope", nil)["scope"].([]any)
	o := b.look(scope, ref{"desk", "link"}).Opened[0]
	if o.Missing != "it is, or goes through, a link whose target is no path" {
		t.Fatalf("%.200q", o.Missing)
	}
	// A replacement that makes the unit's commit older than the branch.
	from := scope[0].(map[string]any)["from"].(string)
	unit := gitIn(t, b.code, "rev-parse", b.branch+"~1")
	other := gitIn(t, b.code, "commit-tree", from+"^{tree}", "-p", unit, "-m", "instead")
	gitIn(t, b.code, "replace", from, other)
	if task := b.look(scope); len(task.Units) != 1 {
		t.Fatal(task.Units)
	}
	gitIn(t, b.code, "replace", "-d", from)
	// What git cannot say is an error, not a commit on the branch.
	answer := []*Unit{{Unit: "model", Repository: "desk", Built: Built{Commit: strings.Repeat("0", 39) + "1"}}}
	if _, err := onBranch(t.Context(), []Repository{{Name: "desk", Path: b.code}}, answer, []Span{{"desk", from, unit}}); err == nil {
		t.Fatal("no error")
	}
}

// A review over two repositories reads both.
func TestAReviewOfTwoRepositories(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	two := newRepository(t, filepath.Join(b.root, "two"))
	b.d.Repositories = append(b.d.Repositories, fakeforma.Repository{Name: "two", Path: two})
	b.unit("search").Repository = "two"
	b.save()
	b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	b.plan("search")
	b.base = gitIn(t, two, "rev-parse", "HEAD")
	b.built("search", map[string]string{"search.txt": "s\n"}, searchVerdicts)
	s := b.review("scope", nil)
	if tips := s["tips"].(map[string]any); tips["desk"] == nil || tips["two"] == nil {
		t.Fatal(tips)
	}
	task := b.look(s["scope"].([]any), ref{"two", "search.txt"}, ref{"desk", "search.txt"})
	if len(task.Repositories) != 2 || len(task.Units) != 2 || !strings.Contains(task.Repositories[0].Diff, "model.txt") ||
		!strings.Contains(task.Repositories[1].Diff, "search.txt") || task.Opened[0].Content != "s\n" || task.Opened[1].Content != "" {
		t.Fatalf("%+v", task)
	}
}

// The question shows no more than the limit as the most, says what a review
// typically costs to the run, counts the evals, and warns when the limit is
// below that.
func TestTheLimitsInTheQuestionOfAReview(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	node := ""
	plan := func(usd float64) (map[string]any, string) {
		t.Helper()
		p, err := b.call("plan", map[string]any{"project": "PRJ-app", "node": node, "max_cost_usd": usd})
		if err != nil {
			t.Fatal(err)
		}
		return p["review"].(map[string]any), p["cost"].(string)
	}
	review, cost := plan(1.5)
	before, _ := review["typical_usd"].(float64)
	if before <= 0 || review["most_usd"] != 1.5 || !strings.Contains(cost, "at most 1.50;") {
		t.Fatal(review, cost)
	}
	b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	node = "model" // with nothing to build
	if _, cost = plan(0.05); !strings.Contains(cost, "at most 0.05") || !strings.Contains(cost, "over the limit, so there would be no review") {
		t.Fatal(cost)
	}
	review, _ = plan(10)
	before, _ = review["typical_usd"].(float64)
	for i := range 100 {
		e := judge(fmt.Sprintf("%s:invariant:%d", modelID, i+2))
		e.Text = strings.Repeat("the text of a line ", 20)
		b.unit("model").Evals = append(b.unit("model").Evals, e)
	}
	b.save()
	if review, _ = plan(10); review["typical_usd"].(float64) <= before {
		t.Fatal(review, before)
	}
}

// A branch is ready only with a pass of every eval that can be run, of this
// design and of the commits that are reviewed.
func TestAnEvalWithNoPassKeepsABranchFromBeingReady(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	evalID := modelID + ":invariant:1"
	scope := b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	notKnown := func(what string) {
		t.Helper()
		got, said := b.settle(scope, nil)
		if got["ready"] != false || !strings.Contains(said, "it is not known whether the evals pass on the final code") || !strings.Contains(said, evalID) {
			t.Fatal(what, got["ready"], said)
		}
	}
	notKnown("no results")
	b.record()
	if got, said := b.settle(scope, nil); got["ready"] != true {
		t.Fatal(said)
	}
	loaded := func(graph, status string) {
		data, err := json.Marshal(Loaded{Forma: "results", Version: 1, Graph: graph, Runner: buildRunner, Results: []Result{{ID: evalID, Status: status}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fakeforma.ResultsFile(b.file), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	loaded("g0", StatusPass)
	notKnown("an older graph")
	loaded("g1", StatusSkip)
	notKnown("a skip")
	loaded("g1", StatusPass)
	// A person's commit after the results were recorded.
	b.onTop(func(git func(...string) string) {
		git("update-index", "--add", "--cacheinfo", "100644,"+git("rev-parse", b.branch+":model.txt")+",more.txt")
	})
	scope = b.review("scope", nil)["scope"].([]any)
	notKnown("a later commit")
}

// An eval that cannot be run is named, and does not keep a branch from being
// ready.
func TestAnEvalThatCannotBeRunIsNamed(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	other := modelID + ":invariant:2"
	b.unit("model").Evals = append(b.unit("model").Evals, fakeforma.Eval{ID: other, Method: NotRun, Why: "no runner"})
	b.save()
	scope := b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	b.record()
	got, said := b.settle(scope, nil)
	if got["ready"] != true || !strings.Contains(said, "These evals cannot be run, and are not checked: model: "+other) {
		t.Fatal(got["ready"], said)
	}
}

// A review of its own runs the evals first: the question lists their commands,
// and the plan says which units the last step of a build runs again.
func TestTheQuestionOfAReviewAloneListsTheCommands(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.unit("model").Evals[0] = command(modelID+":invariant:1", "test ! -e search.txt")
	b.save()
	b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	b.plan("")
	b.built("search", map[string]string{"search.txt": "s\n"}, searchVerdicts)
	b.d.Units = b.d.Units[:2]
	b.d.Nodes = map[string][]string{"model": {"model"}, "search": {"search"}}
	b.save()
	p := b.plan("")
	summary := p["summary"].(string)
	only, _ := json.Marshal(p["only"])
	if p["review_only"] != true || !strings.Contains(summary, "  test ! -e search.txt") || !strings.Contains(summary, "run on this machine as you") ||
		string(only) != `["model","search"]` || p["branch"] == nil {
		t.Fatal(p)
	}
	b.record()
	if got, said := b.settle(b.review("scope", nil)["scope"].([]any), nil); got["ready"] != false || !strings.Contains(said, "an eval does not pass") {
		t.Fatal(said)
	}
}

// A repository that stands on a build's branch holds its work, so a review does
// not read it, and says so. One that is merged is not named.
func TestARepositoryStandingOnItsBuildBranchIsNamed(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	two := newRepository(t, filepath.Join(b.root, "two"))
	b.d.Repositories = append(b.d.Repositories, fakeforma.Repository{Name: "two", Path: two})
	b.unit("search").Repository = "two"
	b.save()
	b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	first := b.branch
	b.plan("search")
	b.base = gitIn(t, two, "rev-parse", "HEAD")
	b.built("search", map[string]string{"search.txt": "s\n"}, searchVerdicts)
	main := gitIn(t, b.code, "symbolic-ref", "--short", "HEAD")
	const line = "desk: its build branch is checked out, so it was not read"
	said := func() (bool, string) {
		t.Helper()
		scope := b.review("scope", nil)["scope"].([]any)
		if len(scope) != 1 {
			t.Fatal(scope)
		}
		got, said := b.settle(scope, nil)
		return got["ready"] == true, said
	}
	b.record()
	for _, to := range [][]string{{"checkout", "-q", first}, {"checkout", "-q", "--detach", first}} {
		gitIn(t, b.code, to...)
		if ready, text := said(); ready || !strings.Contains(text, line) {
			t.Fatal(to, ready, text)
		}
	}
	gitIn(t, b.code, "checkout", "-q", main)
	gitIn(t, b.code, "merge", "-q", "--ff-only", first)
	for _, to := range []string{main, first} {
		gitIn(t, b.code, "checkout", "-q", to)
		if _, text := said(); strings.Contains(text, line) {
			t.Fatal(to, text)
		}
	}
}

// A repository on a build's branch is reviewed also when the design has none of
// its units any more, and a branch of those alone is not.
func TestABranchOfUnitsTheDesignDropped(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	two := newRepository(t, filepath.Join(b.root, "two"))
	b.d.Repositories = append(b.d.Repositories, fakeforma.Repository{Name: "two", Path: two})
	b.unit("search").Repository = "two"
	b.save()
	b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	first := b.branch
	b.plan("search")
	b.base = gitIn(t, two, "rev-parse", "HEAD")
	b.built("search", map[string]string{"search.txt": "s\n"}, searchVerdicts)
	b.d.Units = b.d.Units[:1]
	b.d.Nodes = map[string][]string{"model": {"model"}}
	b.graph, b.d.Graph = "g2", "g2"
	b.save()
	scope := b.review("scope", nil)["scope"].([]any)
	_, task := b.raw(scope)
	gone, _ := json.Marshal(task["units_gone"])
	if len(scope) != 2 || string(gone) != `[{"repository":"two","unit":"search"}]` {
		t.Fatal(scope, string(gone))
	}
	// No eval is of the second repository, whose commit no result is of.
	b.record()
	if got, said := b.settle(scope, nil); got["ready"] != true {
		t.Fatal(said)
	}
	// With model merged, what is left on a branch is of no unit of the design.
	gitIn(t, b.code, "merge", "-q", "--ff-only", first)
	p := b.plan("")
	if p["nothing"] != true || !strings.Contains(p["summary"].(string), "The build branch of two holds no unit of the design") ||
		!strings.Contains(p["summary"].(string), "it was not reviewed") {
		t.Fatal(p)
	}
}

// No command runs a judged eval, so one whose judgement is not of the code as
// it is does not keep a branch from being ready, and is named.
func TestAJudgementOfOtherCodeIsNamed(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	b.plan("search")
	b.built("search", map[string]string{"search.txt": "s\n"}, searchVerdicts)
	b.onTop(func(git func(...string) string) {
		git("update-index", "--add", "--cacheinfo", "100644,"+git("rev-parse", b.branch+":model.txt")+",search.txt")
	})
	b.record()
	got, said := b.settle(b.review("scope", nil)["scope"].([]any), nil)
	if got["ready"] != true || !strings.Contains(said, "These evals are judged, and no judgement of the code as it is stands: search: "+searchID+":invariant:1") {
		t.Fatal(got["ready"], said)
	}
}

// A build on top of a build's branch that is checked out reviews only what it
// added, and says that the rest was not read.
func TestABuildOnTopOfTheCheckedOutBuildBranchIsNotAllOfIt(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	gitIn(t, b.code, "checkout", "-q", b.branch)
	b.base = gitIn(t, b.code, "rev-parse", "HEAD")
	b.plan("search")
	b.built("search", map[string]string{"search.txt": "s\n"}, searchVerdicts)
	b.record()
	got, said := b.settle(b.review("scope", nil)["scope"].([]any), nil)
	if got["ready"] != false || !strings.Contains(said, "desk: its build branch is checked out, so what that branch holds was not read") {
		t.Fatal(got["ready"], said)
	}
}
