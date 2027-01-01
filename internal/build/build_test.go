//go:build darwin || linux

package build

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakeforma"
	"github.com/locusipse/legatus/internal/profile"
	"github.com/locusipse/legatus/internal/testenv"
)

// What a worker the test program is started as takes for its install.
const workerSelf, workerHome, workerCenturion = "LGS_TEST_SELF", "LGS_TEST_HOME", "LGS_TEST_CENTURION"

func TestMain(m *testing.M) {
	// The test program is also the rehearsal's worker, for one that starts it.
	if len(os.Args) == 3 && os.Args[1] == "step" && os.Args[2] == Worker {
		tools := Tools{Self: os.Getenv(workerSelf), Home: os.Getenv(workerHome), Centurion: os.Getenv(workerCenturion)}
		if err := tools.RehearsalWorker(context.Background(), os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv(fakeforma.Env) != "" {
		os.Exit(fakeforma.Main())
	}
	testenv.Clear()
	// No test reads or writes the person's homes or git settings.
	home, err := os.MkdirTemp("", "lgs-build-test-")
	if err != nil {
		panic(err)
	}
	for _, v := range []string{"GIT_CONFIG_GLOBAL", "XDG_CONFIG_HOME", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		os.Unsetenv(v)
	}
	os.Setenv("HOME", home)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	config := "[user]\n\tname = Test\n\temail = test@example.invalid\n[init]\n\tdefaultBranch = main\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(config), 0o600); err != nil {
		panic(err)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// gitIn runs git in a folder and gives what it said.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %s", args, dir, out)
	}
	return strings.TrimRight(string(out), "\n")
}

func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func newRepository(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "commit", "-qm", "start", "--allow-empty")
	return dir
}

const (
	modelID   = "DM-model"
	searchID  = "LIB-search"
	loansID   = "SVC-loans"
	featureID = "FEAT-borrow"
	accept    = featureID + ":accept:1"
)

// searchVerdicts is what a judge says of the two judged evals of search.
const searchVerdicts = `[{"id":"LIB-search:invariant:1","status":"pass","evidence":["a:1"]},
	{"id":"LIB-search:contract:DM-model","status":"pass","evidence":["a:2"]}]`

func command(id, shell string, needs ...string) fakeforma.Eval {
	return fakeforma.Eval{ID: id, Kind: "invariant", Text: "`" + shell + "` succeeds", Method: ByCommand, Commands: [][]string{strings.Fields(shell)}, Needs: needs}
}

func judge(id string) fakeforma.Eval {
	return fakeforma.Eval{ID: id, Kind: "invariant", Text: "It holds.", Method: ByJudge}
}

func unitOf(name, id string, waits []string, evals ...fakeforma.Eval) fakeforma.Unit {
	return fakeforma.Unit{Name: name, ID: id, Key: "k1", Repository: "desk", Language: "go",
		Waits: waits, Covers: slices.Clone(waits), Evals: evals, Spec: "# " + name + "\n"}
}

// A bench is a project of one repository, desk, with three units: search
// requires model and loans requires search, and a feature lands on search and
// loans.
type bench struct {
	t                   *testing.T
	d                   *fakeforma.Design
	file, root, code    string
	tools               Tools
	graph, branch, base string
	only                []any // whose commands the last question lists
	tips                any   // the commits whose results the last step recorded
}

func newBench(t *testing.T) *bench {
	t.Helper()
	root := realDir(t)
	code := newRepository(t, filepath.Join(root, "desk"))
	folder, home := filepath.Join(root, "project"), filepath.Join(root, "home")
	for _, dir := range []string{folder, home} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	b := &bench{t: t, root: root, code: code, file: filepath.Join(root, "design.json")}
	b.d = &fakeforma.Design{ID: "PRJ-app", Name: "desk", Folder: folder, Graph: "g1",
		Repositories: []fakeforma.Repository{{Name: "desk", Path: code}},
		Units: []fakeforma.Unit{
			unitOf("model", modelID, nil, command(modelID+":invariant:1", "test -f model.txt")),
			unitOf("search", searchID, []string{"model"}, judge(searchID+":invariant:1"), judge(searchID+":contract:"+modelID)),
			unitOf("loans", loansID, []string{"search"}, fakeforma.Eval{ID: accept, Kind: "accept", Text: "A loan is made.", Method: ByJudge, Needs: []string{"search"}}),
		},
		Nodes: map[string][]string{"model": {"model"}, "search": {"search"}, "loans": {"loans"}, "borrow": {"search", "loans"}},
	}
	b.save()
	b.tools = Tools{Forma: fakeforma.Script(t, root, b.file), Home: home}
	return b
}

func (b *bench) save() { b.d.Save(b.t, b.file) }

func (b *bench) unit(name string) *fakeforma.Unit {
	for i := range b.d.Units {
		if b.d.Units[i].Name == name {
			return &b.d.Units[i]
		}
	}
	b.t.Fatal("no unit", name)
	return nil
}

// add puts a unit at the end of the plan.
func (b *bench) add(name string, evals ...fakeforma.Eval) {
	b.d.Units = append(b.d.Units, unitOf(name, "LIB-"+name, nil, evals...))
	b.d.Nodes[name] = []string{name}
	b.save()
}

// call runs a step as a workflow does. A plan that names no profiles is given
// an approved one of each repository, with no command: lgs build starts no run
// without.
func (b *bench) call(name string, input map[string]any) (map[string]any, error) {
	b.t.Helper()
	if _, said := input["profiles"]; name == "plan" && !said {
		all := map[string]profile.Entry{}
		for _, r := range b.d.Repositories {
			all[r.Name] = profile.Entry{Repository: r.Name}
		}
		data, err := json.Marshal(all)
		if err != nil {
			b.t.Fatal(err)
		}
		input = maps.Clone(input)
		input["profiles"] = string(data)
	}
	data, err := json.Marshal(input)
	if err != nil {
		b.t.Fatal(err)
	}
	var out strings.Builder
	if err := b.tools.Step(context.Background(), "build-"+name, strings.NewReader(string(data)), &out); err != nil {
		return nil, err
	}
	var answer map[string]any
	if err := json.Unmarshal([]byte(out.String()), &answer); err != nil {
		b.t.Fatalf("%s: %v: %s", name, err, out.String())
	}
	return answer, nil
}

// plan plans a build of a node, and the steps that follow are of that build.
func (b *bench) plan(node string) map[string]any {
	b.t.Helper()
	plan, err := b.call("plan", map[string]any{"project": "PRJ-app", "node": node, "max_cost_usd": 10})
	if err != nil {
		b.t.Fatal(err)
	}
	if only, ok := plan["only"].([]any); ok {
		b.only = only
	}
	if graph, ok := plan["graph"].(string); ok {
		b.graph = graph
		b.branch, _ = plan["branch"].(string)
		b.base = plan["repositories"].([]any)[0].(map[string]any)["base"].(string)
	}
	return plan
}

// step runs a step of the build that was planned. more is what else it is
// given.
func (b *bench) step(name, unit string, more ...map[string]any) map[string]any {
	b.t.Helper()
	input := map[string]any{"project": "PRJ-app", "unit": unit, "graph": b.graph, "branch": b.branch, "base": b.base}
	if name == "record" {
		input["only"] = b.only
	}
	for _, m := range more {
		for k, v := range m {
			input[k] = v
		}
	}
	answer, err := b.call(name, input)
	if err != nil {
		b.t.Fatal(name, unit, err)
	}
	return answer
}

// given reads a JSON object for a step.
func given(t *testing.T, text string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func refusedAs(t *testing.T, answer map[string]any, kind string) {
	t.Helper()
	if answer["refused"] != kind {
		t.Fatalf("got %v, want a refusal of kind %s", answer, kind)
	}
}

// planned is the units of a plan, by stage.
func planned(plan map[string]any) string {
	var stages []string
	list, _ := plan["stages"].([]any)
	for _, s := range list {
		var names []string
		for _, batch := range s.([]any) {
			for _, u := range batch.([]any) {
				names = append(names, u.(map[string]any)["unit"].(string))
			}
		}
		stages = append(stages, strings.Join(names, " "))
	}
	return strings.Join(stages, ", ")
}

// A tried is a unit's work, checked and not yet committed.
type tried struct {
	b        *bench
	unit     string
	outcomes map[string]any
}

// try writes files, removes those with no content, and checks the unit.
func (b *bench) try(unit string, files map[string]string, verdicts string) tried {
	b.t.Helper()
	ready := b.step("prepare", unit)
	worktree, ok := ready["worktree"].(string)
	if !ok {
		b.t.Fatalf("prepare %s: %v", unit, ready)
	}
	for name, content := range files {
		path := filepath.Join(worktree, name)
		var err error
		if content == "" {
			err = os.Remove(path)
		} else if err = os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			err = os.WriteFile(path, []byte(content), 0o644)
		}
		if err != nil {
			b.t.Fatal(err)
		}
	}
	taken := b.step("take", unit)
	at := map[string]any{"base": taken["base"], "tree": taken["tree"]}
	checked := b.step("check", unit, at)
	at["commands"], at["checked"] = checked["results"], checked["checked"]
	var list []any
	if err := json.Unmarshal([]byte(verdicts), &list); err != nil {
		b.t.Fatal(err)
	}
	at["verdicts"] = list
	return tried{b, unit, at}
}

func (w tried) commit() map[string]any {
	w.b.t.Helper()
	return w.b.step("commit", w.unit, w.outcomes)
}

// given adds what the judge's turn that asked for names was given, as the run
// does.
func (w tried) given(names ...string) tried {
	w.b.t.Helper()
	w.outcomes["given"] = w.b.step("look", w.unit, map[string]any{"open": names, "judge": true, "base": ""})["given"]
	return w
}

func (b *bench) built(unit string, files map[string]string, verdicts string) {
	b.t.Helper()
	if made := b.try(unit, files, verdicts).commit(); made["commit"] == nil {
		b.t.Fatalf("%s: %v", unit, made)
	}
}

// loaded is the results forma was last given, by eval ID.
func (b *bench) loaded() (map[string]string, string) {
	b.t.Helper()
	data, err := os.ReadFile(fakeforma.ResultsFile(b.file))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, "" // nothing was loaded
	} else if err != nil {
		b.t.Fatal(err)
	}
	var file Loaded
	if err := json.Unmarshal(data, &file); err != nil {
		b.t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range file.Results {
		out[r.ID] = r.Status
	}
	return out, string(data)
}

// statuses records the build and gives the loaded results by eval ID.
func (b *bench) statuses() map[string]string {
	b.t.Helper()
	b.step("record", "", map[string]any{"results": []any{}})
	out, _ := b.loaded()
	return out
}

// amend changes the files of the tip of the build branch, as a person does.
func (b *bench) amend(files map[string]string) {
	b.t.Helper()
	other := filepath.Join(b.t.TempDir(), "w")
	gitIn(b.t, b.code, "worktree", "add", "-q", "--detach", other, b.branch)
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(other, name), []byte(content), 0o644); err != nil {
			b.t.Fatal(err)
		}
	}
	gitIn(b.t, other, "add", "-A")
	gitIn(b.t, other, "commit", "-q", "--amend", "-m", gitIn(b.t, other, "log", "-1", "--format=%B")+"\nAmended.\n")
	gitIn(b.t, b.code, "update-ref", "refs/heads/"+b.branch, gitIn(b.t, other, "rev-parse", "HEAD"))
	gitIn(b.t, b.code, "worktree", "remove", other)
}

// before commits files of the person's and places units, then plans again.
func (b *bench) before(files, places map[string]string) {
	b.t.Helper()
	for name, content := range files {
		path := filepath.Join(b.code, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			b.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			b.t.Fatal(err)
		}
	}
	gitIn(b.t, b.code, "add", "-A")
	gitIn(b.t, b.code, "commit", "-qm", "before", "--allow-empty")
	for name, path := range places {
		b.unit(name).Path = path
	}
	b.save()
	b.plan("")
}

// opened is what a turn is given of the files asked for, by name: the content,
// or why there is none.
func (b *bench) opened(unit string, names ...string) map[string]string {
	b.t.Helper()
	var task struct {
		Opened []struct{ Path, Content, Missing string }
	}
	answer := b.step("look", unit, map[string]any{"open": names, "base": ""})
	if err := json.Unmarshal([]byte(answer["task"].(string)), &task); err != nil {
		b.t.Fatal(err, answer)
	}
	out := map[string]string{}
	for _, f := range task.Opened {
		out[f.Path] = f.Content + f.Missing
	}
	return out
}

func TestSettle(t *testing.T) {
	evals := []Eval{
		{ID: "cmd", Method: ByCommand},
		{ID: "seen", Method: ByJudge},
		{ID: "budget", Method: NotRun, Why: "nothing is measured"},
	}
	pass := func(id string, evidence ...string) Outcome {
		return Outcome{ID: id, Status: StatusPass, Evidence: evidence}
	}
	statuses := func(commands, verdicts []Outcome) string {
		results, passed := Settle(evals, commands, verdicts)
		var s []string
		for _, r := range results {
			s = append(s, r.Status)
		}
		if passed {
			s = append(s, "passed")
		}
		return strings.Join(s, " ")
	}
	for name, c := range map[string]struct {
		commands, verdicts []Outcome
		want               string
	}{
		"all":         {[]Outcome{pass("cmd")}, []Outcome{pass("seen", "a.go:3")}, "pass pass skip passed"},
		"no evidence": {[]Outcome{pass("cmd")}, []Outcome{pass("seen", " ")}, "pass fail skip"},
		"no verdict":  {[]Outcome{pass("cmd")}, nil, "pass fail skip"},
		"judge skips": {[]Outcome{pass("cmd")}, []Outcome{{ID: "seen", Status: "skip"}}, "pass fail skip"},
		"the judge cannot pass a command or a skip": {nil, []Outcome{pass("cmd", "x"), pass("seen", "x"), pass("budget", "x")}, "fail pass skip"},
		"a pass and then a fail":                    {[]Outcome{pass("cmd")}, []Outcome{pass("seen", "x"), {ID: "seen", Status: "fail"}}, "pass fail skip"},
		"a fail and then a pass":                    {[]Outcome{{ID: "cmd", Status: "fail"}, pass("cmd")}, []Outcome{pass("seen", "x")}, "fail pass skip"},
	} {
		if got := statuses(c.commands, c.verdicts); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestACommandIsEndedWithAllItStarted(t *testing.T) {
	t.Setenv("LEGATUS_HOME", "/nowhere")
	t.Setenv("FORMA_HOME", "/nowhere")
	t.Setenv("GIT_DIR", "/nowhere")
	t.Setenv("CENTURION_HOME", "/nowhere")
	// Which slots the step holds does reach a command.
	t.Setenv("CENTURION_POOL_LEASE", "/the/lease")
	t.Setenv("CENTURION_POOL_DATABASE", "/the/database")
	dir := t.TempDir()
	got := RunCommands(context.Background(), dir, Eval{Commands: [][]string{{"sh", "-c", "sleep 30 & wait"}}}, lasting(100*time.Millisecond))
	if got.Status != StatusFail || !strings.Contains(got.Detail, "did not end") {
		t.Fatalf("%+v", got)
	}
	got = RunCommands(context.Background(), dir, Eval{Commands: [][]string{{"sh", "-c", "test -z \"$LEGATUS_HOME$FORMA_HOME$GIT_DIR$CENTURION_HOME\" && test \"$CENTURION_POOL_LEASE $CENTURION_POOL_DATABASE\" = '/the/lease /the/database' && test \"$GIT_CONFIG_NOSYSTEM\" = 1"}, {"false"}, {"true"}}}, lasting(time.Minute))
	if got.Status != StatusFail || strings.Count(got.Detail, "succeeded") != 1 || !strings.Contains(got.Detail, "`false` failed") {
		t.Fatalf("%+v", got)
	}
}

func TestCommitOnceAndRecordOnlyWhatIsThere(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	head := gitIn(t, b.code, "rev-parse", "HEAD")
	plan := b.plan("")
	if got := planned(plan); got != "model, search, loans" {
		t.Fatalf("plan: %q %v", got, plan)
	}
	if s := plan["summary"].(string); !strings.Contains(s, "  test -f model.txt") || !strings.Contains(s, "new branch forma/build-1") {
		t.Fatalf("summary: %s", s)
	}
	if refs := gitIn(t, b.code, "for-each-ref", "--format=%(refname)"); strings.Contains(refs, "forma") {
		t.Fatalf("plan wrote: %s", refs)
	}

	// A unit whose command fails is not committed.
	refusedAs(t, b.try("model", map[string]string{"wrong.txt": "x\n"}, `[]`).commit(), "failed")
	b.step("clean", "")
	// Nor is one that requires a unit that is not built.
	refusedAs(t, b.try("search", map[string]string{"search.txt": "x\n"}, searchVerdicts).commit(), "waits")
	b.step("clean", "")

	work := b.try("model", map[string]string{"model.txt": "model\n"}, `[]`)
	made := work.commit()
	if made["already"] != false {
		t.Fatalf("commit: %v", made)
	}
	if second := work.commit(); second["already"] != true || second["commit"] != made["commit"] {
		t.Fatalf("committed twice: %v", second)
	}
	message := gitIn(t, b.code, "log", "-1", "--format=%B", b.branch)
	for _, want := range []string{"Build: model", "Forma-Unit: " + modelID, "Forma-Key: k1", "Forma-Eval: " + modelID + ":invariant:1 pass"} {
		if !strings.Contains(message, want) {
			t.Fatalf("message: %s", message)
		}
	}
	if gitIn(t, b.code, "rev-parse", "HEAD") != head || gitIn(t, b.code, "status", "--porcelain", "--ignored") != "" {
		t.Fatal("the person's checkout changed")
	}

	failure := given(t, `{"results":[{"id":"LIB-search:invariant:1","status":"fail","detail":"it writes"},
		{"id":"FEAT-borrow:accept:1","status":"pass"}]}`)
	for range 2 {
		recorded := b.step("record", "", failure)
		// The pass that no commit holds is not taken.
		if recorded["loaded"] != 2.0 || recorded["pass"] != 1.0 || recorded["fail"] != 1.0 {
			t.Fatalf("record: %v", recorded)
		}
	}

	if removed := b.step("clean", ""); len(removed["removed"].([]any)) != 1 || strings.Count(gitIn(t, b.code, "worktree", "list"), "\n") != 0 {
		t.Fatalf("clean: %v", removed)
	}
	b.step("clean", "")

	// The next build goes on from the branch, and builds only what is left.
	first := b.branch
	next := b.plan("")
	from := next["repositories"].([]any)[0].(map[string]any)["from"]
	if planned(next) != "search, loans" || next["branch"] != "forma/build-2" || from != "forma/build-1" {
		t.Fatalf("next: %v", next)
	}
	if only := b.plan("model"); only["review_only"] != true {
		t.Fatalf("model only: %v", only)
	}
	if got := planned(b.plan("borrow")); got != "search, loans" {
		t.Fatalf("a feature: %s", got)
	}
	// A branch the checkout has moved past is not gone on from, and said so.
	gitIn(t, b.code, "commit", "-qm", "mine", "--allow-empty")
	moved := b.plan("")
	if planned(moved) != "model, search, loans" || !strings.Contains(moved["summary"].(string), "forma/build-1 is not merged") {
		t.Fatalf("after the checkout moved: %v", moved)
	}
	// A branch that is gone holds nothing: the unit was never built. The test's
	// own branch is deleted as a person would.
	gitIn(t, b.code, "update-ref", "-d", "refs/heads/"+first)
	if got := planned(b.plan("")); got != "model, search, loans" {
		t.Fatalf("after the branch is gone: %s", got)
	}
}

func TestRefusals(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.plan("")
	if got := b.plan("nothing"); got["refused"] != "node" {
		t.Fatal(got)
	}

	mine := filepath.Join(b.code, "mine.txt")
	if err := os.WriteFile(mine, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	refusedAs(t, b.plan(""), "dirty")
	refusedAs(t, b.step("prepare", "model"), "dirty")
	if err := os.Remove(mine); err != nil {
		t.Fatal(err)
	}

	// The person's own branch is never written.
	if _, err := b.call("prepare", map[string]any{"project": "PRJ-app", "unit": "model", "graph": b.graph, "branch": "main", "base": b.base}); err == nil {
		t.Fatal("a branch of the person's")
	}
	gitIn(t, b.code, "checkout", "-q", "-b", b.branch)
	refusedAs(t, b.step("prepare", "model"), "branch")
	gitIn(t, b.code, "checkout", "-q", "main")
	gitIn(t, b.code, "branch", "-q", "-d", b.branch)

	// A turn's reply writes inside the unit's worktree and nowhere else.
	worktree := b.step("prepare", "model")["worktree"].(string)
	if strings.HasPrefix(worktree, b.code) || !strings.HasPrefix(worktree, b.tools.Home) {
		t.Fatal("the worktree is at", worktree)
	}
	if err := os.Symlink(b.code, filepath.Join(worktree, "out")); err != nil {
		t.Fatal(err)
	}
	written := b.step("write", "model", given(t, `{"write":[{"path":"../x","content":"x"},{"path":"/tmp/x","content":"x"},{"path":".git","content":"x"},
		{"path":"a/.GIT/config","content":"x"},{"path":"out/mine","content":"x"},{"path":"sub/model.txt","content":"m\n"}]}`))
	if n := len(written["not_written"].([]any)); n != 5 {
		t.Fatalf("write: %v", written)
	}
	if status := gitIn(t, b.code, "status", "--porcelain", "--ignored"); status != "" {
		t.Fatalf("written into the checkout: %s", status)
	}
	task := b.step("look", "model", given(t, `{"open":["sub/model.txt","out","nothing"],"failures":"it failed","base":""}`))["task"].(string)
	for _, want := range []string{`"task":"build"`, `"path":"sub/model.txt","content":"m\n"`, `"path":"out","missing":"it is no regular file"`,
		`"path":"nothing","missing":"there is no such file"`, `"failures":"it failed"`, "# model"} {
		if !strings.Contains(task, want) {
			t.Fatalf("no %s in the builder's task: %s", want, task)
		}
	}
	if strings.Contains(task, `"evals"`) {
		t.Fatalf("the builder is given the judge's evals: %s", task)
	}
	refusedAs(t, b.step("look", "search", given(t, `{"judge":true,"base":""}`)), "worktree")
	if removed := b.step("clean", ""); len(removed["removed"].([]any)) != 1 || strings.Count(gitIn(t, b.code, "worktree", "list"), "\n") != 0 {
		t.Fatalf("clean: %v", removed)
	}

	// Two units that write one file differently do not merge.
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	b.step("clean", "")
	ready := b.step("prepare", "search")
	// As if it had been prepared before the other unit was committed.
	gitIn(t, ready["worktree"].(string), "checkout", "-q", "--detach", b.base)
	b.step("write", "search", given(t, `{"write":[{"path":"model.txt","content":"another\n"}]}`))
	clash := b.step("take", "search")
	refusedAs(t, b.step("commit", "search", given(t, `{"verdicts":`+searchVerdicts+`}`), map[string]any{"tree": clash["tree"]}), "conflict")

	// A design that changed since the plan is noticed before writing.
	b.d.Graph = "g2"
	b.save()
	refusedAs(t, b.step("prepare", "model"), "graph-changed")
	refusedAs(t, b.step("record", ""), "graph-changed")
	b.d.Uncommitted = true
	b.save()
	refusedAs(t, b.plan(""), "uncommitted")
}

func TestNotGreenIsNotPlanned(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.d.Open = []string{"desk.which"}
	b.save()
	got := b.plan("model")
	refusedAs(t, got, "green")
	if why := got["why"].(string); !strings.Contains(why, "desk.which") || !strings.Contains(why, "lgs forma queue --project desk") {
		t.Fatal(why)
	}
}

func TestResultsAreOfTheFinalCode(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.add("shelf", command("LIB-shelf:invariant:1", "grep -q shelf shelf.txt"))
	b.add("late")
	b.plan("")
	b.built("shelf", map[string]string{"shelf.txt": "shelf\n"}, `[]`)
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	b.built("search", map[string]string{"search.txt": "find\n"}, searchVerdicts)
	before := b.statuses()
	if before["LIB-shelf:invariant:1"] != "pass" || before[searchID+":invariant:1"] != "pass" {
		t.Fatalf("before: %v", before)
	}
	b.built("late", map[string]string{"shelf.txt": "other\n", "model.txt": "changed\n"}, `[]`)
	after := b.statuses()
	// The command runs again on the branch; what the judge read has changed.
	if after["LIB-shelf:invariant:1"] != "fail" || after[searchID+":invariant:1"] != "skip" || after[modelID+":invariant:1"] != "pass" {
		t.Fatalf("after: %v", after)
	}
}

func TestNoticesCodeThatIsGone(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.add("shelf", command("LIB-shelf:invariant:1", "test -f shelf.txt"))
	b.plan("")
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	// A unit that removes what another built is not committed.
	refusedAs(t, b.try("shelf", map[string]string{"shelf.txt": "s\n", "model.txt": ""}, `[]`).commit(), "undoes")

	// Nor is what a person reverted still built.
	b.step("clean", "")
	gitIn(t, b.code, "merge", "-q", "--ff-only", b.branch)
	if got := b.plan("model"); got["nothing"] != true {
		t.Fatalf("merged: %v", got)
	}
	gitIn(t, b.code, "rm", "-q", "model.txt")
	gitIn(t, b.code, "commit", "-qm", "remove")
	plan := b.plan("model")
	if planned(plan) != "model" || !strings.Contains(plan["summary"].(string), "removed or reverted") {
		t.Fatalf("reverted: %v", plan)
	}
}

func TestChecksAgainWhenTheBranchMoved(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.add("shelf", command("LIB-shelf:invariant:1", "test ! -e model.txt"))
	b.plan("")
	// shelf passes before model is there, and is committed after.
	work := b.try("shelf", map[string]string{"shelf.txt": "s\n"}, `[]`)
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	refused := work.commit()
	refusedAs(t, refused, "merged")
	if !strings.Contains(refused["why"].(string), "test ! -e model.txt") || len(refused["results"].([]any)) != 1 {
		t.Fatalf("refused: %v", refused)
	}
	if log := gitIn(t, b.code, "log", "--format=%s", b.branch); strings.Contains(log, "Build: shelf") {
		t.Fatalf("committed: %s", log)
	}
}

func TestViewNamesAndHidden(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.unit("model").Path, b.unit("search").Path = "model", "search"
	b.save()
	b.plan("")
	b.built("model", map[string]string{"model/model.go": "secret\n", "model.txt": "model\n"}, `[]`)
	b.step("prepare", "search")
	b.step("write", "search", given(t, `{"write":[{"path":"search/café.txt","content":"au lait\n"}]}`))
	task := b.step("look", "search", given(t, `{"open":["model/model.go"],"base":""}`))["task"].(string)
	for _, want := range []string{`"path":"search/café.txt","content":"au lait\n"`, `"path":"model/model.go","missing":"it is part of a unit`} {
		if !strings.Contains(task, want) {
			t.Fatalf("no %s in %s", want, task)
		}
	}
	if judged := b.step("look", "search", given(t, `{"open":["model/model.go"],"judge":true,"base":""}`))["task"].(string); !strings.Contains(judged, "secret") {
		t.Fatalf("the judge reads all: %s", judged)
	}
}

func TestTheBranchHasANumberNoRepositoryHas(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	second := newRepository(t, filepath.Join(b.root, "two"))
	gitIn(t, second, "branch", "forma/build-3")
	// Its number counts though it holds no unit, also with no commit checked out.
	third := newRepository(t, filepath.Join(b.root, "three"))
	gitIn(t, third, "branch", "forma/build-7")
	gitIn(t, third, "checkout", "-q", "--orphan", "empty")
	b.d.Repositories = append(b.d.Repositories, fakeforma.Repository{Name: "two", Path: second})
	b.save()
	if plan := b.plan(""); plan["branch"] != "forma/build-4" {
		t.Fatalf("branch: %v", plan)
	}
	b.d.Repositories = append(b.d.Repositories, fakeforma.Repository{Name: "three", Path: third})
	b.save()
	if plan := b.plan(""); plan["branch"] != "forma/build-8" {
		t.Fatalf("branch: %v", plan)
	}
}

func TestTheGateShowsAllOrIsNotAsked(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.add("shelf", command("LIB-shelf:invariant:1", "true "+strings.Repeat("a", 16000)), command("LIB-shelf:invariant:2", "rm -rf build"))
	refused := b.plan("")
	refusedAs(t, refused, "too-large")
	if !strings.Contains(refused["why"].(string), "lgs build <node>") {
		t.Fatal(refused)
	}
	if got := planned(b.plan("model")); got != "model" {
		t.Fatalf("a part of it: %q", got)
	}
}

func TestTheGateOfAPartLeavesOutTheRest(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.add("shelf", command("LIB-shelf:invariant:1", "true "+strings.Repeat("a", 8000)))
	b.add("late", command("LIB-late:invariant:1", "true "+strings.Repeat("b", 8000)))
	b.add("small", command("LIB-small:invariant:1", "true"))
	b.plan("shelf")
	b.built("shelf", map[string]string{"shelf.txt": "s\n"}, `[]`)
	b.built("late", map[string]string{"late.txt": "l\n"}, `[]`)
	plan := b.plan("small")
	if planned(plan) != "small" || !strings.Contains(plan["summary"].(string), "they are not run again") {
		t.Fatalf("plan: %v", plan)
	}
	if only, _ := plan["only"].([]any); len(only) != 1 || only[0] != "small" {
		t.Fatalf("only: %v", plan["only"])
	}
}

// pair adds two units that need nothing of each other, and the accept line of
// a feature that lands on both and needs the code of both.
func pair(b *bench) {
	line := func(needs string) fakeforma.Eval {
		return fakeforma.Eval{ID: "FEAT-both:accept:1", Kind: "accept", Method: ByCommand,
			Commands: [][]string{{"test", "-f", "shelf.txt"}, {"test", "-f", "late.txt"}}, Needs: []string{needs}}
	}
	b.add("shelf")
	b.add("late", line("shelf"))
	b.unit("shelf").Shared = []fakeforma.Eval{line("late")}
	b.save()
}

func TestAnAcceptLineWaitsForAllItNeeds(t *testing.T) {
	t.Parallel()
	const both = "FEAT-both:accept:1"
	for _, order := range [][2]string{{"shelf", "late"}, {"late", "shelf"}} {
		first, second := order[0], order[1]
		b := newBench(t)
		pair(b)
		summary := b.plan(first)["summary"].(string)
		if !strings.Contains(summary, both+" needs "+second+", which this build does not build") {
			t.Fatalf("the gate does not say: %s", summary)
		}
		// The other is not built: the accept line is not held against this one.
		b.built(first, map[string]string{first + ".txt": "x\n"}, `[]`)
		// A skip, or, when its own unit is the one not built, no result.
		if got := b.statuses()[both]; got != "skip" && got != "" {
			t.Fatalf("%s alone: %q", first, got)
		}
		// Once the other is there the line runs, whichever unit owns it.
		refusedAs(t, b.try(second, map[string]string{"wrong.txt": "x\n"}, `[]`).commit(), "failed")
		b.step("prepare", second, map[string]any{"fresh": true})
		b.built(second, map[string]string{second + ".txt": "x\n"}, `[]`)
		if got := b.statuses()[both]; got != "pass" {
			t.Fatalf("%s then %s: %q", first, second, got)
		}
	}
}

func TestAJudgedPassIsOfTheCodeTheJudgeRead(t *testing.T) {
	t.Parallel()
	invariant := searchID + ":invariant:1"
	// A sibling changes, before the commit, what was judged.
	b := newBench(t)
	b.plan("")
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	work := b.try("search", map[string]string{"search.txt": "find\n"}, searchVerdicts)
	other := filepath.Join(t.TempDir(), "w")
	gitIn(t, b.code, "worktree", "add", "-q", "--detach", other, b.branch)
	if err := os.WriteFile(filepath.Join(other, "model.txt"), []byte("UNSAFE\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, other, "commit", "-qam", "a sibling")
	gitIn(t, b.code, "update-ref", "refs/heads/"+b.branch, gitIn(t, other, "rev-parse", "HEAD"))
	gitIn(t, b.code, "worktree", "remove", other)
	if made := work.commit(); made["commit"] == nil {
		t.Fatal(made)
	}
	if got := b.statuses()[invariant]; got != "skip" {
		t.Fatalf("changed before the commit: %q", got)
	}

	// A file that was under a unit's path before its build.
	b = newBench(t)
	b.add("shelf", command("LIB-shelf:invariant:1", "true"))
	b.before(map[string]string{"search/a.go": "safe\n"}, map[string]string{"search": "search"})
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	b.built("search", map[string]string{"search/a_test.go": "test\n"}, searchVerdicts)
	if got := b.statuses()[invariant]; got != "pass" {
		t.Fatalf("placed: %q", got)
	}
	b.built("shelf", map[string]string{"search/a.go": "UNSAFE\n"}, `[]`)
	if got := b.statuses()[invariant]; got != "skip" {
		t.Fatalf("a file that was there before: %q", got)
	}
}

func TestNoticesCodeOfAnEarlierBuild(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.add("shelf", command("LIB-shelf:invariant:1", "true"))
	b.plan("")
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	replan := func(n int) {
		t.Helper()
		b.step("clean", "")
		b.d.Graph, b.unit("model").Key = fmt.Sprint("g", n), fmt.Sprint("k", n)
		b.save()
		b.plan("")
	}
	// The rebuild writes another file; what the first build wrote is still the
	// unit's.
	replan(2)
	b.built("model", map[string]string{"notes.txt": "n\n"}, `[]`)
	refusedAs(t, b.try("shelf", map[string]string{"shelf.txt": "s\n", "model.txt": ""}, `[]`).commit(), "undoes")

	// What a person removed before the unit was built again is not missed for
	// good.
	remove := func(name string) {
		t.Helper()
		b.step("clean", "")
		gitIn(t, b.code, "merge", "-q", "--ff-only", b.branch)
		gitIn(t, b.code, "rm", "-q", name)
		gitIn(t, b.code, "commit", "-qm", "remove "+name)
	}
	remove("model.txt")
	replan(3)
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	remove("notes.txt")
	replan(4)
	b.built("model", map[string]string{"model.txt": "model\nagain\n"}, `[]`)
	if got := b.plan("model"); got["review_only"] != true {
		t.Fatalf("built again for good: %v", got)
	}
}

// A placed path holds its files, whatever the case of its letters. Forma gives
// it clean.
func TestPlacedPathsAsWritten(t *testing.T) {
	t.Parallel()
	invariant := searchID + ":invariant:1"
	for _, place := range []struct{ path, file string }{
		{"model", "model/old.go"},
		{"Model", "model/old.go"},
		{"model.js", "model.js"},
	} {
		t.Run(place.path, func(t *testing.T) {
			b := newBench(t)
			b.add("shelf", command("LIB-shelf:invariant:1", "true"))
			b.before(map[string]string{place.file: "secret\n"}, map[string]string{"model": place.path})
			b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
			b.step("prepare", "search")
			if got := b.opened("search", place.file)[place.file]; !strings.HasPrefix(got, "it is part of a unit") {
				t.Fatalf("the builder is given %q", got)
			}
			b.built("search", map[string]string{"search.txt": "find\n"}, searchVerdicts)
			if got := b.statuses()[invariant]; got != "pass" {
				t.Fatalf("before: %q", got)
			}
			b.built("shelf", map[string]string{place.file: "BROKEN\n"}, `[]`)
			if got := b.statuses()[invariant]; got != "skip" {
				t.Fatalf("after its code changed: %q", got)
			}
		})
	}
}

// A file is the code of the unit placed closest above it.
func TestHidesTheCodeOfRequiredUnitsOnly(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name           string
		places         map[string]string
		hidden, opened []string
	}{
		{"required inside the unit", map[string]string{"search": "app", "model": "app/model"},
			[]string{"app/model/m.go"}, []string{"app/s.go"}},
		{"the unit inside what it requires", map[string]string{"model": "app", "search": "app/search"},
			[]string{"app/m.go"}, []string{"app/search/s.go"}},
		{"a unit that is not placed", map[string]string{"model": "app/model"},
			[]string{"app/model/m.go"}, []string{"app/s.go"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBench(t)
			files := map[string]string{}
			for _, name := range slices.Concat(c.hidden, c.opened) {
				files[name] = "code\n"
			}
			b.before(files, c.places)
			b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
			b.step("prepare", "search")
			got := b.opened("search", slices.Concat(c.hidden, c.opened)...)
			for _, name := range c.hidden {
				if !strings.HasPrefix(got[name], "it is part of a unit") {
					t.Errorf("%s: %q", name, got[name])
				}
			}
			for _, name := range c.opened {
				if got[name] != "code\n" {
					t.Errorf("%s: %q", name, got[name])
				}
			}
		})
	}
}

// A judged pass is of the files the judge was given, wherever they are.
func TestAJudgedPassIsOfTheFilesTheJudgeWasGiven(t *testing.T) {
	t.Parallel()
	invariant := searchID + ":invariant:1"
	for _, c := range []struct {
		name    string
		changes map[string]string
		want    string
	}{
		{"a file it read", map[string]string{"lib/util": "BROKEN\n"}, "skip"},
		{"a file it asked for that was not there", map[string]string{"lib/later": "BROKEN\n"}, "skip"},
		{"another file", map[string]string{"lib/other": "changed\n"}, "pass"},
	} {
		// Before the unit is committed, by a sibling, and after.
		for _, early := range []bool{true, false} {
			t.Run(fmt.Sprint(c.name, early), func(t *testing.T) {
				b := newBench(t)
				b.add("shelf", command("LIB-shelf:invariant:1", "true"))
				b.before(map[string]string{"lib/util": "safe\n", "lib/other": "o\n"},
					map[string]string{"model": "model", "search": "search", "loans": "loans", "shelf": "shelf"})
				b.built("model", map[string]string{"model.txt": "model\n", "model/m.go": "m\n"}, `[]`)
				work := b.try("search", map[string]string{"search/s.go": "find\n"}, searchVerdicts).given("lib/util", "lib/later")
				commit := func() {
					if made := work.commit(); made["commit"] == nil {
						t.Fatal(made)
					}
				}
				if !early {
					commit()
				}
				b.built("shelf", c.changes, `[]`)
				if early {
					commit()
				}
				if got := b.statuses()[invariant]; got != c.want {
					t.Fatalf("before the commit %v: %q, want %q", early, got, c.want)
				}
			})
		}
	}
}

// What passed of a build's commit does not pass of a commit that was amended.
func TestAnAmendedCommit(t *testing.T) {
	t.Parallel()
	invariant, shelf := searchID+":invariant:1", "LIB-shelf:invariant:1"
	b := newBench(t)
	b.add("shelf", command(shelf, "grep -q shelf shelf.txt"))
	b.plan("")
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	b.built("search", map[string]string{"search.txt": "find\n"}, searchVerdicts)
	b.amend(nil) // the message alone
	if got := b.statuses()[invariant]; got != "pass" {
		t.Fatalf("its message amended: %q", got)
	}
	b.amend(map[string]string{"search.txt": "BROKEN\n"})
	if got := b.statuses()[invariant]; got != "skip" {
		t.Fatalf("judged: %q", got)
	}
	// A command runs again, also on the tip itself.
	b.built("shelf", map[string]string{"shelf.txt": "shelf\n"}, `[]`)
	b.amend(map[string]string{"shelf.txt": "BROKEN\n"})
	if got := b.statuses()[shelf]; got != "fail" {
		t.Fatalf("command: %q", got)
	}
}

// An accept line of a feature on units in two repositories is run by no build
// and held against no unit.
func TestAnAcceptLineAcrossRepositories(t *testing.T) {
	t.Parallel()
	const both = "FEAT-both:accept:1"
	b := newBench(t)
	second := newRepository(t, filepath.Join(b.root, "two"))
	b.d.Repositories = append(b.d.Repositories, fakeforma.Repository{Name: "two", Path: second})
	b.add("shelf", fakeforma.Eval{ID: both, Kind: "accept", Method: NotRun, Why: Apart})
	b.unit("shelf").Repository = "two"
	b.save()
	plan := b.plan("")
	if !strings.Contains(plan["summary"].(string), both+" is about units in more than one repository") {
		t.Fatalf("the gate: %v", plan["summary"])
	}
	desk := b.base
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	b.base = plan["repositories"].([]any)[1].(map[string]any)["base"].(string)
	if b.base == desk {
		t.Log("both repositories start from the same commit")
	}
	b.built("shelf", map[string]string{"shelf.txt": "s\n"}, `[]`)
	if got := b.statuses()[both]; got != "skip" {
		t.Fatalf("%q", got)
	}
	if _, data := b.loaded(); !strings.Contains(data, "units in more than one repository") {
		t.Fatal(data)
	}
}

// No build can run a budget that names no command, so none replaces what
// another runner said of it.
func TestKeepsAnotherRunnersResultOfWhatItCannotRun(t *testing.T) {
	t.Parallel()
	budget, shelf := "LIB-shelf:budget:1", "LIB-shelf:invariant:1"
	for _, status := range []string{"pass", "fail"} {
		b := newBench(t)
		b.add("shelf", fakeforma.Eval{ID: budget, Kind: "budget", Method: NotRun, Why: "nothing is measured"}, command(shelf, "true"))
		b.plan("")
		b.built("shelf", map[string]string{"shelf.txt": "s\n"}, `[]`)
		if got := b.statuses(); got[budget] != "skip" || got[shelf] != "pass" {
			t.Fatalf("before: %v", got)
		}
		data, err := json.Marshal(Loaded{Forma: "results", Version: 1, Graph: b.graph, Runner: "my ci",
			Results: []Result{{ID: budget, Status: status}, {ID: shelf, Status: "fail"}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fakeforma.ResultsFile(b.file), data, 0o600); err != nil {
			t.Fatal(err)
		}
		// Twice: after the first, the file is a build's.
		for range 2 {
			if got := b.statuses(); got[budget] != status || got[shelf] != "pass" {
				t.Fatalf("after: %v", got)
			}
		}
	}
}

// Code of a unit placed inside another's folder is not the other's.
func TestAJudgedPassOutlivesAUnitInsideItsFolder(t *testing.T) {
	t.Parallel()
	invariant := searchID + ":invariant:1"
	b := newBench(t)
	b.add("shelf", command("LIB-shelf:invariant:1", "true"))
	b.before(nil, map[string]string{"model": "model", "search": "app", "shelf": "app/shelf"})
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	b.built("search", map[string]string{"app/s.go": "find\n"}, searchVerdicts)
	b.built("shelf", map[string]string{"app/shelf/b.go": "put\n"}, `[]`)
	if got := b.statuses()[invariant]; got != "pass" {
		t.Fatalf("a file of the unit inside: %q", got)
	}
	b.amend(map[string]string{"app/s.go": "BROKEN\n"})
	if got := b.statuses()[invariant]; got != "skip" {
		t.Fatalf("its own file: %q", got)
	}
}

// Accept lines that are not run do not fill the gate.
func TestTheGateNamesAFewOfWhatIsNotRun(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	var lines []fakeforma.Eval
	for i := range 201 {
		lines = append(lines, fakeforma.Eval{ID: fmt.Sprintf("FEAT-both:accept:%d", i+1), Kind: "accept", Method: ByJudge, Needs: []string{"late"}})
	}
	b.add("shelf", lines...)
	b.add("late")
	summary := b.plan("shelf")["summary"].(string)
	if strings.Count(summary, " needs late, which") != 5 || !strings.Contains(summary, "196 more need a unit this build does not build") {
		t.Fatalf("the gate: %q", summary)
	}
}

// No build runs an eval of a node that is no unit: what another runner said of
// it stays, and one with no result is skipped.
func TestKeepsAnotherRunnersResultOfWhatNoUnitHas(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.d.Unowned = []string{"PROD-x:invariant:1", "PROD-x:invariant:2", "PROD-x:invariant:3"}
	b.save()
	b.plan("model")
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	data, err := json.Marshal(Loaded{Forma: "results", Version: 1, Graph: b.graph, Runner: "my ci",
		Results: []Result{{ID: "PROD-x:invariant:1", Status: StatusPass}, {ID: "PROD-x:invariant:2", Status: StatusFail}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeforma.ResultsFile(b.file), data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Twice: after the first, the file is a build's.
	for range 2 {
		got := b.statuses()
		if got["PROD-x:invariant:1"] != StatusPass || got["PROD-x:invariant:2"] != StatusFail || got["PROD-x:invariant:3"] != StatusSkip {
			t.Fatalf("%v", got)
		}
	}
}

func lasting(d time.Duration) func([]string) time.Duration {
	return func([]string) time.Duration { return d }
}

// The steps run a build's commands by the profiles the run was started with,
// which each is given: nothing on this machine changes them under it.
func TestABuildRunsItsCommandsByItsProfile(t *testing.T) {
	b := newBench(t)
	b.unit("model").Evals = []fakeforma.Eval{command(modelID+":invariant:1", "sleep 3")}
	b.save()
	if err := os.WriteFile(filepath.Join(b.code, "Makefile"), []byte("a:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, b.code, "add", "Makefile")
	gitIn(t, b.code, "commit", "-q", "-m", "Makefile")
	profiles := func(seconds int) map[string]any {
		data, err := json.Marshal(map[string]profile.Entry{"desk": {Repository: "desk",
			Files:    map[string]string{"Makefile": strings.TrimSpace(gitIn(t, b.code, "rev-parse", "HEAD:Makefile"))},
			Commands: []profile.Command{{Argv: []string{"sleep"}, TimeoutSeconds: seconds}}}})
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"profiles": string(data)}
	}
	// With commands and no profile nothing is planned: as after a change of the
	// design that gave a repository its first command.
	none := map[string]any{"project": "PRJ-app", "node": "model", "max_cost_usd": 10, "profiles": ""}
	if refused, err := b.call("plan", none); err != nil || refused["refused"] != "unprofiled" || refused["cost"] != nil ||
		!strings.Contains(fmt.Sprint(refused["why"]), "there is no profile of desk yet") || !strings.Contains(fmt.Sprint(refused["why"]), "next lgs build drafts it") {
		t.Error("a plan with no profile:", refused, err)
	}
	b.plan("model")
	with := profiles(1)
	with["project"], with["node"], with["max_cost_usd"] = "PRJ-app", "model", 10

	// A commit made while a question waited: the plan does not take the profile.
	stale := profiles(1)
	stale["profiles"] = strings.Replace(stale["profiles"].(string), strings.TrimSpace(gitIn(t, b.code, "rev-parse", "HEAD:Makefile")), strings.Repeat("0", 40), 1)
	stale["project"], stale["node"], stale["max_cost_usd"] = "PRJ-app", "model", 10
	if refused, err := b.call("plan", stale); err != nil || refused["refused"] != "profile" || !strings.Contains(fmt.Sprint(refused["why"]), "Makefile") {
		t.Error("the plan took a profile that is out of date:", refused, err)
	}

	ready := b.step("prepare", "model")
	// The build changes the file the profile was drawn from.
	if err := os.WriteFile(filepath.Join(ready["worktree"].(string), "Makefile"), []byte("b:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	taken := b.step("take", "model")
	at := map[string]any{"base": taken["base"], "tree": taken["tree"]}
	checked := b.step("check", "model", at, profiles(1))
	if said := fmt.Sprint(checked["results"]); !strings.Contains(said, "did not end in 1s") {
		t.Fatal("check did not end the command at the profile's limit:", said)
	}
	at["commands"] = []any{map[string]any{"id": modelID + ":invariant:1", "status": "pass"}}
	at["checked"], at["verdicts"] = checked["checked"], []any{}
	if made := b.step("commit", "model", at); made["commit"] == nil {
		t.Fatal(made)
	}
	// The last step runs a unit's commands again when the branch is past its commit.
	after := strings.TrimSpace(gitIn(t, b.code, "commit-tree", b.branch+"^{tree}", "-p", b.branch, "-m", "after"))
	gitIn(t, b.code, "update-ref", "refs/heads/"+b.branch, after)
	recorded := b.step("record", "", profiles(1))
	if said := fmt.Sprint(recorded["outdated"]); !strings.Contains(said, "Makefile of desk changed") {
		t.Error("record does not say that the profile's file changed:", said)
	}
	if results, data := b.loaded(); results[modelID+":invariant:1"] != StatusFail || !strings.Contains(data, "did not end in 1s") {
		t.Error("record did not end the command at the profile's limit:", data)
	}
}

// A step runs a command the profile marks heavy only when it holds a slot: one
// that holds none says so, and has run and written nothing.
func TestAHeavyCommandRunsOnlyInAStepThatHoldsASlot(t *testing.T) {
	b := newBench(t)
	ran := filepath.Join(t.TempDir(), "ran")
	heavy := command(modelID+":invariant:1", "sh")
	heavy.Commands = [][]string{{"sh", "-c", "echo x >>" + ran}}
	b.unit("model").Evals = []fakeforma.Eval{heavy}
	b.save()
	data, err := json.Marshal(map[string]profile.Entry{"desk": {Repository: "desk",
		Commands: []profile.Command{{Argv: []string{"sh"}, Heavy: true}}}})
	if err != nil {
		t.Fatal(err)
	}
	with := func(held bool, more map[string]any) map[string]any {
		out := map[string]any{"profiles": string(data), "held": held}
		maps.Copy(out, more)
		return out
	}
	times := func() int {
		said, _ := os.ReadFile(ran)
		return strings.Count(string(said), "x")
	}
	needs := func(step, unit string, in map[string]any) {
		t.Helper()
		before := times()
		if got := b.step(step, unit, with(false, in)); got["needs_slot"] != true || times() != before {
			t.Fatal(step, "ran with no slot:", got, times())
		}
	}
	b.plan("model")
	ready := b.step("prepare", "model")
	if err := os.WriteFile(filepath.Join(ready["worktree"].(string), "model.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	taken := b.step("take", "model")
	at := map[string]any{"base": taken["base"], "tree": taken["tree"]}
	needs("check", "model", at)
	checked := b.step("check", "model", with(true, at))
	if times() != 1 {
		t.Fatal(checked)
	}
	at["commands"] = []any{map[string]any{"id": modelID + ":invariant:1", "status": "pass"}}
	at["verdicts"] = []any{}
	// What would be committed is not what was checked: the command runs again,
	// so the commit asks for a slot first. A commit of what was checked takes none.
	at["checked"] = strings.Repeat("0", 40)
	needs("commit", "model", at)
	at["checked"] = checked["checked"]
	if made := b.step("commit", "model", with(false, at)); made["commit"] == nil || times() != 1 {
		t.Fatal(made, times())
	}
	after := strings.TrimSpace(gitIn(t, b.code, "commit-tree", b.branch+"^{tree}", "-p", b.branch, "-m", "after"))
	gitIn(t, b.code, "update-ref", "refs/heads/"+b.branch, after)
	needs("record", "", nil)
	if results, _ := b.loaded(); len(results) != 0 {
		t.Fatal("recorded with no slot:", results)
	}
	b.step("record", "", with(true, nil))
	if results, _ := b.loaded(); results[modelID+":invariant:1"] != StatusPass || times() != 2 {
		t.Fatal(results, times())
	}
}
