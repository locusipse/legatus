//go:build darwin || linux

package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/build"
	"github.com/locusipse/legatus/internal/fakedaemon"
	"github.com/locusipse/legatus/internal/fakeforma"
	"github.com/locusipse/legatus/internal/faketerm"
	"github.com/locusipse/legatus/internal/profile"
	"github.com/locusipse/legatus/internal/run"
)

// A builds is the stand-ins of newLinked with a forma that answers from a
// design: project app of one repository, desk, where search requires model.
type builds struct {
	*linked
	d      *fakeforma.Design
	design string
	code   string
}

func newBuilds(t *testing.T) *builds {
	t.Helper()
	l := newLinked(t)
	b := &builds{linked: l, design: l.root + "/design.json", code: l.root + "/shop"}
	unit := func(name string, waits ...string) fakeforma.Unit {
		return fakeforma.Unit{Name: name, ID: "ID-" + name, Key: "k1", Repository: "desk", Waits: append([]string{}, waits...),
			Evals: []fakeforma.Eval{{ID: "ID-" + name + ":invariant:1", Method: build.ByCommand, Commands: [][]string{{"true"}}}}, Spec: "# " + name}
	}
	b.d = &fakeforma.Design{ID: "PRJ-app", Name: "app", Folder: l.root + "/app", Graph: "g1",
		Repositories: []fakeforma.Repository{{Name: "desk", Path: b.code}},
		Units:        []fakeforma.Unit{unit("model"), unit("search", "model")},
		Nodes:        map[string][]string{"model": {"model"}},
	}
	b.d.Save(t, b.design)
	b.profiled(b.d.Folder)
	if err := os.Remove(l.root + "/bin/forma"); err != nil {
		t.Fatal(err)
	}
	fakeforma.Script(t, l.root+"/bin", b.design)
	l.write("bin/centurion", `#!/bin/sh
case "$1 $2" in
"workflow list") echo '{"format":"centurion.workflows.v1","folders":[],"workflows":[{"name":"legatus/build","entry":"lgs-legatus","problems":[]},{"name":"legatus/build-unit","entry":"lgs-legatus","problems":[]},{"name":"legatus/review","entry":"lgs-legatus","problems":[]},{"name":"legatus/assess","entry":"lgs-legatus","problems":[]}]}' ;;
"workflow install") ;;
"version ") echo 'centurion 0.5.0' ;;
"grant carry") echo 'Usage: centurion grant carry [OPTIONS]' ;;
"delivery start") echo 'Usage: centurion delivery start [OPTIONS] <bundle>' ;;
"pool list") echo 'Usage: centurion pool list [OPTIONS]' ;;
"eval --allow-program") echo 'error: /dev/null/no is not a directory or an eval file' >&2; exit 2 ;;
*) exit 2 ;;
esac
`, 0o755)
	return b
}

// profiled gives the project an approved profile that is never out of date.
func (b *builds) profiled(folder string) {
	b.t.Helper()
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", b.code}, args...)...).Output()
		if err != nil {
			b.t.Fatal(args, err)
		}
		return strings.TrimSpace(string(out))
	}
	if err := profile.Keep(folder, profile.Entry{Repository: "desk", Branch: git("symbolic-ref", "--short", "HEAD"), Commit: git("rev-parse", "HEAD"),
		Commands: []profile.Command{}}); err != nil {
		b.t.Fatal(err)
	}
}

// run runs lgs in a folder, outside a terminal.
func (b *builds) run(dir string, args ...string) (int, string) {
	cmd := b.command(args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return exit(err), string(out)
}

// committed makes the commit a build of the unit would have made.
func (b *builds) committed(unit, branch string) {
	b.t.Helper()
	for _, args := range [][]string{
		{"checkout", "-q", "-b", branch},
		{"commit", "-q", "--allow-empty", "-m", "Build: " + unit + "\n\nForma-Unit: ID-" + unit + "\nForma-Key: k1"},
		{"checkout", "-q", "-"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", b.code, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...).CombinedOutput(); err != nil {
			b.t.Fatal(string(out))
		}
	}
}

func (b *builds) built(id string) (in struct {
	Project  string            `json:"project"`
	Node     string            `json:"node"`
	MaxUSD   float64           `json:"max_cost_usd"`
	Env      map[string]string `json:"env"`
	LGS      string            `json:"lgs"`
	Programs []string          `json:"programs"`
}) {
	b.t.Helper()
	if err := json.Unmarshal([]byte(b.linked.d.Input(id)), &in); err != nil {
		b.t.Fatal(err)
	}
	return in
}

func TestWhatStopsABuildEarly(t *testing.T) {
	b := newBuilds(t)
	for _, args := range [][]string{{"build", "--max-cost", "0.01"}, {"build", "--max-cost", "much"}, {"build", "--max-cost", "50.01"}} {
		if code, out := b.run(b.code, args...); code != ExitUsage {
			t.Error(args, code, out)
		}
	}
	b.d.Open = []string{"app.which"}
	b.d.Save(t, b.design)
	code, out := b.run(b.code, "build", "app")
	for _, want := range []string{"app.which", "nothing is built", "lgs forma queue --project app"} {
		if code != ExitFailed || !strings.Contains(out, want) {
			t.Error(code, "no", want, "in", out)
		}
	}
	b.d.Open, b.d.Uncommitted = nil, true
	b.d.Save(t, b.design)
	if code, out := b.run(b.code, "build", "app"); code != ExitFailed || !strings.Contains(out, "not committed") {
		t.Error(code, out)
	}
	b.d.Uncommitted = false
	b.d.Save(t, b.design)
	if code, out := b.run(b.code, "build", "nothing", "app"); code != ExitFailed || !strings.Contains(out, "no node nothing") {
		t.Error(code, out)
	}
	b.committed("model", "forma/build-1")
	// Built, reviewed: said again, and nothing is started.
	b.reviewed("run-old", "forma/build-1", "Review: no blocking finding.")
	if code, out := b.run(b.code, "build", "model", "app"); code != ExitOK || !strings.Contains(out, "there is nothing to build: 1 units are built and current") ||
		!strings.Contains(out, "Review: no blocking finding.") {
		t.Error(code, out)
	}
	// What the plan would refuse is refused before a run: a limit too small, a
	// repository with changes and one git cannot commit in.
	b.d.Units = append(b.d.Units, fakeforma.Unit{Name: "loans", ID: "ID-loans", Key: "k1", Repository: "desk", Waits: []string{}})
	b.d.Save(t, b.design)
	if code, out := b.run(b.code, "build", "--max-cost", "0.05", "app"); code != ExitFailed || !strings.Contains(out, "--max-cost sets the limit") {
		t.Error(code, out)
	}
	untracked := filepath.Join(b.code, "untracked")
	if err := os.WriteFile(untracked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := b.run(b.code, "build", "app"); code != ExitFailed || !strings.Contains(out, "1 file with changes that are not committed") {
		t.Error(code, out)
	}
	if err := os.Remove(untracked); err != nil {
		t.Fatal(err)
	}
	nobody := b.command("build", "app")
	nobody.Dir = b.code
	// The identity of the tests' commits comes from the environment here.
	nobody.Env = append(slices.DeleteFunc(nobody.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "GIT_AUTHOR_") || strings.HasPrefix(v, "GIT_COMMITTER_") || strings.HasPrefix(v, "GIT_CONFIG_GLOBAL=")
	}), "GIT_CONFIG_GLOBAL="+os.DevNull)
	if out, err := nobody.CombinedOutput(); exit(err) != ExitFailed || !strings.Contains(string(out), "git has no identity to commit with") {
		t.Error(exit(err), string(out))
	}
	// A forma without units.
	b.write("bin/forma", "#!/bin/sh\nexit 2\n", 0o755)
	if code, out := b.run(b.code, "build", "app"); code != 4 {
		t.Error(code, out)
	}
	if n := len(b.linked.d.Runs()); n != 1 {
		t.Error(n, "runs")
	}
}

// reviewed records, as the daemon keeps it, a completed review of the branch
// as it is now.
func (b *builds) reviewed(id, branch string, lines ...string) {
	b.t.Helper()
	b.reviewedFor(b.d.Graph, id, branch, lines...)
}

// reviewedFor is reviewed, for the design with this graph, or for one that was
// not kept when it is empty.
func (b *builds) reviewedFor(graph, id, branch string, lines ...string) {
	b.t.Helper()
	tip, err := exec.Command("git", "-C", b.code, "rev-parse", branch).Output()
	if err != nil {
		b.t.Fatal(err)
	}
	result, err := json.Marshal(map[string]any{"project": "PRJ-app", "reviewed": true, "graph": graph,
		"tips": map[string]string{"desk": strings.TrimSpace(string(tip))}, "lines": lines})
	if err != nil {
		b.t.Fatal(err)
	}
	b.linked.d.Make(id, "", "legatus/review", `{}`, time.Now())
	b.linked.d.Complete(id, string(result))
}

// With nothing to build, a branch that no completed review read is reviewed: a
// run is started for it, and a review of other tips does not count.
func TestABranchThatWasNotReviewedStartsARun(t *testing.T) {
	for name, arrange := range map[string]func(*builds){
		"no record": func(*builds) {},
		"other tips": func(b *builds) {
			b.committed("model", "forma/build-1")
			b.reviewed("run-old", "forma/build-1")
			b.committed("search", "forma/build-2")
		},
		"another project's review of the same tips": func(b *builds) {
			b.committed("model", "forma/build-1")
			b.reviewed("run-old", "forma/build-1")
			tip, err := exec.Command("git", "-C", b.code, "rev-parse", "forma/build-1").Output()
			if err != nil {
				b.t.Fatal(err)
			}
			b.linked.d.Complete("run-old", `{"project":"PRJ-other","reviewed":true,"tips":{"desk":"`+strings.TrimSpace(string(tip))+`"}}`)
		},
		"a review that did not complete": func(b *builds) {
			b.committed("model", "forma/build-1")
			b.linked.d.Make("run-old", "", "legatus/review", `{}`, time.Now())
			b.linked.d.Complete("run-old", `{"project":"PRJ-app","reviewed":false}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBuilds(t)
			arrange(b)
			if name == "no record" {
				b.committed("model", "forma/build-1")
			}
			started := len(b.linked.d.Runs())
			b.linked.d.Script(func(id string) { b.linked.d.End(id, "completed", `{"summary":"Reviewed."}`) }, nil)
			code, out := b.run(b.code, "build", "model", "app")
			if code != ExitOK || !strings.Contains(out, "Reviewed.") || len(b.linked.d.Runs()) != started+1 {
				t.Fatal(code, out, b.linked.d.Runs())
			}
		})
	}
}

// A build that is checked out, or merged, holds nothing a review reads: lgs
// says that no review of it is recorded and how to get one, or what the
// recorded one found.
func TestABuildThatIsCheckedOut(t *testing.T) {
	git := func(b *builds, args ...string) {
		b.t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", b.code}, args...)...).CombinedOutput(); err != nil {
			b.t.Fatal(string(out))
		}
	}
	for name, arrange := range map[string]struct {
		do          func(*builds)
		says, never string
	}{
		"checked out, not reviewed": {func(b *builds) { git(b, "checkout", "-q", "forma/build-1") },
			"No review of what is checked out is recorded", "Review:"},
		"merged, not reviewed": {func(b *builds) { git(b, "merge", "-q", "--ff-only", "forma/build-1") },
			"check out the commit its branch started from", "Review:"},
		"checked out, reviewed": {func(b *builds) {
			b.reviewed("run-old", "forma/build-1", "Review: the branch is not ready to merge: 1 blocking finding.")
			git(b, "checkout", "-q", "forma/build-1")
		}, "Review: the branch is not ready to merge: 1 blocking finding.", "No review of"},
		"merged, reviewed": {func(b *builds) {
			b.reviewed("run-old", "forma/build-1", "Review: no blocking finding.")
			git(b, "merge", "-q", "--ff-only", "forma/build-1")
		}, "Review: no blocking finding.", "No review of"},
		"checked out, reviewed for a design it did not keep": {func(b *builds) {
			b.reviewedFor("", "run-old", "forma/build-1", "Review: no blocking finding.")
			git(b, "checkout", "-q", "forma/build-1")
		}, "does not say which design it was of", "Review: no"},
		"built on after the review": {func(b *builds) {
			b.reviewed("run-old", "forma/build-1", "Review: no blocking finding.")
			git(b, "checkout", "-q", "forma/build-1")
			b.committed("search", "forma/build-2")
			git(b, "checkout", "-q", "forma/build-2")
		}, "No review of what is checked out is recorded", "Review: no"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBuilds(t)
			b.committed("model", "forma/build-1")
			arrange.do(b)
			runs := len(b.linked.d.Runs())
			code, out := b.run(b.code, "build", "model", "app")
			if code != ExitOK || !strings.Contains(out, "there is nothing to build: 1 units are built and current") ||
				!strings.Contains(out, arrange.says) || strings.Contains(out, arrange.never) || len(b.linked.d.Runs()) != runs {
				t.Fatal(code, out)
			}
		})
	}
}

// A branch of units the design no longer has is said not to be reviewed, and
// nothing is started for it.
func TestABranchOfDroppedUnitsStartsNoRun(t *testing.T) {
	b := newBuilds(t)
	b.committed("model", "forma/build-1")
	b.committed("search", "forma/build-1b")
	for _, args := range [][]string{{"merge", "-q", "--ff-only", "forma/build-1"},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "merge", "-q", "--no-edit", "forma/build-1b"}} {
		if out, err := exec.Command("git", append([]string{"-C", b.code}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	b.committed("loans", "forma/build-2")
	code, out := b.run(b.code, "build", "app")
	if code != ExitOK || !strings.Contains(out, "there is nothing to build: 2 units are built and current") ||
		!strings.Contains(out, "The build branch of desk holds no unit of the design") || len(b.linked.d.Runs()) != 0 {
		t.Fatal(code, out, b.linked.d.Runs())
	}
}

// One argument is a project when forma knows one by it, else a node of the
// project of the current directory. Asking again joins the run.
func TestABuildIsStartedOnceAndJoined(t *testing.T) {
	b := newBuilds(t)
	b.linked.d.Script(func(id string) {}, nil)
	term := faketerm.Start(t, b.command("build", "model", "app"))
	term.Wait("at most 10.00 USD")
	term.Send("q")
	term.Exit()
	if n := len(b.linked.d.Runs()); n != 1 {
		t.Fatal(n, "runs", term.Text())
	}
	in := b.built("run-1")
	if in.Project != "PRJ-app" || in.Node != "model" || in.MaxUSD != 10 || in.Env["LEGATUS_HOME"] != b.root+"/l" || !strings.Contains(in.Env["LGS_GIT"], "t@example.invalid") {
		t.Fatalf("%+v", in)
	}
	for _, name := range []string{"HOME", "PATH", "TMPDIR"} {
		if _, ok := in.Env[name]; ok {
			t.Error("a step is given", name)
		}
	}
	// Leaving the screen did not stop it: asking again, with another limit,
	// joins it and says its limit.
	term = faketerm.Start(t, b.command("build", "app", "--max-cost", "3"))
	term.Wait("at most 10.00 USD")
	term.Wait("keeps the node and the options it was started with")
	b.linked.d.End("run-1", "completed", `{"summary":"Built."}`)
	finished(t, term, "Built.")
	if n := len(b.linked.d.Runs()); n != 1 {
		t.Fatal(n, "runs")
	}
}

// A build is started with the programs its commands name: what it may run is
// fixed when it starts.
func TestABuildIsStartedWithTheProgramsOfItsCommands(t *testing.T) {
	b := newBuilds(t)
	b.linked.d.Script(func(id string) { b.linked.d.End(id, "completed", `{"summary":"Nothing was changed."}`) }, nil)
	b.d.Units[1].Evals[0].Commands = [][]string{{"true"}, {"scripts/check", "-v"}}
	b.d.Save(t, b.design)
	if code, out := b.run(b.code, "build", "app"); code != ExitOK {
		t.Fatal(code, out)
	}
	in := b.built("run-1")
	found, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{in.LGS, found, "PRJ-app/desk:./scripts/check"}; !slices.Equal(in.Programs, want) {
		t.Errorf("%q, want %q", in.Programs, want)
	}
}

// What a build could never run is said before anything is paid.
func TestACommandThatCannotBeRunStartsNoBuild(t *testing.T) {
	b := newBuilds(t)
	b.write("bin/claude", "#!/bin/sh\n", 0o755)
	for word, want := range map[string]string{
		"claude": "claude or codex", "no-such-program": "not found", "../check": "inside the repository",
	} {
		b.d.Units[1].Evals[0].Commands = [][]string{{word}}
		b.d.Save(t, b.design)
		code, out := b.run(b.code, "build", "app")
		if code != ExitFailed || !strings.Contains(out, want) || !strings.Contains(out, word) {
			t.Error(word, code, out)
		}
	}
	if n := len(b.linked.d.Runs()); n != 0 {
		t.Fatal(n, "runs")
	}
	// Also before a profile is drafted, which is paid.
	if err := os.Remove(profile.Path(b.d.Folder)); err != nil {
		t.Fatal(err)
	}
	b.linked.d.Script(func(id string) { b.linked.d.End(id, "completed", `{"cost_usd":0.1}`) }, nil)
	b.d.Units[1].Evals[0].Commands = [][]string{{"no-such-program"}}
	b.d.Save(t, b.design)
	if code, out := b.run(b.code, "build", "app"); code != ExitFailed || !strings.Contains(out, "not found") {
		t.Error(code, out)
	}
	if n := len(b.linked.d.Runs()); n != 0 {
		t.Fatal(n, "runs")
	}
}

// The run may start its own lgs unasked, so a project's command that comes to
// it by a name, a path or a link starts no build.
func TestACommandThatRunsTheRunsLgsStartsNoBuild(t *testing.T) {
	b := newBuilds(t)
	self, _, err := locate()
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(b.linked.root, "wrap")
	if err := os.Symlink(self, link); err != nil {
		t.Fatal(err)
	}
	b.write("other/lgs", "#!/bin/sh\n", 0o755)
	for _, word := range []string{"lgs", self, link, filepath.Join(b.linked.root, "other/lgs")} {
		b.d.Units[1].Evals[0].Commands = [][]string{{word, "update"}}
		b.d.Save(t, b.design)
		code, out := b.run(b.code, "build", "app")
		if code != ExitFailed || !strings.Contains(out, "by its path") || !strings.Contains(out, "nothing was started") {
			t.Error(word, code, out)
		}
	}
	if n := len(b.linked.d.Runs()); n != 0 {
		t.Fatal(n, "runs")
	}
}

// Without --max-cost, a build is started with build.max_cost of the settings.
func TestABuildIsStartedWithTheSetLimit(t *testing.T) {
	b := newBuilds(t)
	b.linked.d.Script(func(id string) { b.linked.d.End(id, "completed", `{"summary":"Nothing was changed."}`) }, nil)
	b.write("l/config.toml", "[build]\nmax_cost = 3\n", 0o600)
	if code, out := b.run(b.code, "build", "app"); code != ExitOK {
		t.Fatal(code, out)
	}
	if in := b.built("run-1"); in.MaxUSD != 3 {
		t.Errorf("%+v", in)
	}
}

func TestOneArgumentNamesANodeOrAProject(t *testing.T) {
	for arg, node := range map[string]string{"model": "model", "app": ""} {
		b := newBuilds(t)
		b.linked.d.Script(func(id string) { b.linked.d.End(id, "completed", `{"summary":"Nothing was changed."}`) }, nil)
		b.write("links.json", `{"project":"PRJ-app","links":[]}`, 0o644)
		if code, out := b.run(b.code, "build", arg); code != ExitOK {
			t.Fatal(arg, code, out)
		}
		if in := b.built("run-1"); in.Project != "PRJ-app" || in.Node != node {
			t.Errorf("%s: %+v", arg, in)
		}
	}
}

// What a build that ended early left is recorded and removed.
func TestStoppingTidiesWhatABuildLeft(t *testing.T) {
	b := newBuilds(t)
	step := b.command("step", "build-prepare")
	base, err := exec.Command("git", "-C", b.code, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(b.root, "l"), 0o700); err != nil {
		t.Fatal(err)
	}
	step.Stdin = strings.NewReader(`{"project":"PRJ-app","unit":"model","graph":"g1","branch":"forma/build-1","base":"` + strings.TrimSpace(string(base)) + `"}`)
	if out, err := step.CombinedOutput(); err != nil || !strings.Contains(string(out), `"worktree"`) {
		t.Fatal(err, string(out))
	}
	code, out := b.run(b.code, "build", "--stop", "app")
	if code != ExitOK || !strings.Contains(out, "no build of app is under way") {
		t.Fatal(code, out)
	}
	left, err := exec.Command("git", "-C", b.code, "worktree", "list").Output()
	if err != nil || strings.Count(string(left), "\n") != 1 {
		t.Fatal(string(left), err)
	}
}

func TestABuildOnATerminal(t *testing.T) {
	b := newBuilds(t)
	d := b.linked.d
	d.Script(func(id string) {
		d.Open(id, fakedaemon.Gate{ID: "g1", Kind: "approval", Prompt: "Build 2 units of app. Approve to start."})
	}, func(run string, _ fakedaemon.Answer) {
		d.End(run, "completed", `{"summary":"2 units built on forma/build-1. Nothing is merged or pushed."}`)
	})
	term := faketerm.Start(t, b.command("build", "app"))
	term.Wait("Approve to start")
	decide(term, true, "")
	finished(t, term, "Nothing is merged or pushed.")
}

// steps runs a step of a run as Centurion does: the command is given HOME,
// GIT_CONFIG_NOSYSTEM, what its grant passes on from the daemon's environment
// and what the run's input holds and the grant allows, and nothing else.
func (b *builds) steps(bundle string, daemon []string, input map[string]string) func(step string, in map[string]any) map[string]any {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join("../../workflows", bundle, "bundle.json"))
	if err != nil {
		b.t.Error(err)
	}
	var manifest struct {
		Needs []struct {
			Capability string
			Limits     struct {
				Env struct{ Pass, Allow []string }
			}
		}
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		b.t.Error(err)
	}
	// The test program is lgs when this says so.
	env := []string{commandEnv + "=1", "HOME=" + b.root + "/run-home", "GIT_CONFIG_NOSYSTEM=1"}
	for _, g := range manifest.Needs {
		if g.Capability != "process.exec" {
			continue
		}
		for _, v := range daemon {
			if name, _, _ := strings.Cut(v, "="); slices.Contains(g.Limits.Env.Pass, name) {
				env = append(env, v)
			}
		}
		for name, value := range input {
			if !slices.Contains(g.Limits.Env.Allow, name) {
				b.t.Errorf("%s: the grant does not allow %s, which the input holds", bundle, name)
			}
			env = append(env, name+"="+value)
		}
	}
	return func(step string, in map[string]any) map[string]any {
		said, err := json.Marshal(in)
		if err != nil {
			b.t.Error(err)
		}
		cmd := b.command("step", step)
		cmd.Env, cmd.Stdin = env, strings.NewReader(string(said))
		var out, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &stderr
		answer := map[string]any{}
		if err := cmd.Run(); err != nil {
			b.t.Errorf("%s: %v: %s", step, err, stderr.String())
		} else if err := json.Unmarshal([]byte(out.String()), &answer); err != nil {
			b.t.Errorf("%s: %v: %s", step, err, out.String())
		}
		return answer
	}
}

// A build whose repository has no profile, or one that is out of date, says so
// and has it drafted before it starts. Only an approved one starts the build.
func TestABuildNeedsACurrentProfile(t *testing.T) {
	b := newBuilds(t)
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", b.code, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(string(out))
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(b.code, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", name)
		git("commit", "-q", "-m", name)
	}
	if err := os.Remove(profile.Path(b.d.Folder)); err != nil {
		t.Fatal(err)
	}
	commit("Makefile", "test:\n\ttrue\n")
	// The script runs in the daemon's goroutine.
	var approve atomic.Bool
	var asked atomic.Int32
	b.linked.d.Script(func(id string) {
		var in struct {
			Project      string            `json:"project"`
			Env          map[string]string `json:"env"`
			Repositories []unprofiled      `json:"repositories"`
		}
		if json.Unmarshal([]byte(b.linked.d.Input(id)), &in) == nil && len(in.Repositories) > 0 {
			asked.Add(1)
			if approve.Load() {
				r := in.Repositories[0]
				// The steps of the run write it, with the environment Centurion
				// would give them.
				step := b.steps("assess", b.command().Env, in.Env)
				of := map[string]any{"project": in.Project, "repository": r.Name, "branch": r.Branch, "commit": r.Commit}
				step("assess-read", of)
				of["commands"] = []profile.Command{{Argv: []string{"true"}, Heavy: true}}
				step("assess-check", of)
				step("assess-write", of)
			}
		}
		b.linked.d.End(id, "completed", `{"summary":"Done."}`)
	}, nil)
	code, out := b.run(b.code, "build", "app")
	if code != ExitFailed || !strings.Contains(out, "there is no profile of desk yet") || !strings.Contains(out, "no build was started") || len(b.linked.d.Runs()) != 1 {
		t.Fatal(code, out, b.linked.d.Runs())
	}
	approve.Store(true)
	if code, out := b.run(b.code, "build", "app"); code != ExitOK || len(b.linked.d.Runs()) != 3 {
		t.Fatal(code, out, b.linked.d.Runs())
	}
	// The run's input holds what was approved.
	runs := b.linked.d.Runs()
	var given struct {
		Profiles string `json:"profiles"`
	}
	var held map[string]profile.Entry
	for _, id := range runs {
		if err := json.Unmarshal([]byte(b.linked.d.Input(id)), &given); err != nil {
			t.Fatal(err)
		}
	}
	if err := json.Unmarshal([]byte(given.Profiles), &held); err != nil || len(held["desk"].Commands) != 1 || !held["desk"].Commands[0].Heavy {
		t.Fatal(given.Profiles, err)
	}
	// A change to another file leaves it good, also on a new branch, which is
	// told whose it uses.
	main := git("symbolic-ref", "--short", "HEAD")
	git("checkout", "-q", "-b", "topic")
	commit("README.md", "read me")
	if code, out := b.run(b.code, "build", "app"); code != ExitOK || asked.Load() != 2 ||
		!strings.Contains(out, "the profile of desk is that of branch "+main+": branch topic has none of its own") {
		t.Fatal(code, out, asked.Load())
	}
	// A build file that is added is said, and the profile stays.
	commit("CMakeLists.txt", "project(x)\n")
	if code, out := b.run(b.code, "build", "app"); code != ExitOK || asked.Load() != 2 ||
		!strings.Contains(out, "CMakeLists.txt of desk: a build file that the profile was not drawn from") || !strings.Contains(out, `"CMakeLists.txt": "" to "files"`) {
		t.Fatal(code, out, asked.Load())
	}
	commit("Makefile", "test:\n\tfalse\n")
	if code, out := b.run(b.code, "build", "app"); code != ExitOK || !strings.Contains(out, "out of date: Makefile changed") || asked.Load() != 3 {
		t.Fatal(code, out, asked.Load())
	}
}

// A build that goes on from a build branch keeps its profile under that
// branch: the one of the branch that is checked out stays as it was.
func TestAProfileOfABuildBranchIsKeptUnderIt(t *testing.T) {
	b := newBuilds(t)
	b.committed("model", "forma/build-1")
	entries, _, _, _, err := profiles(t.Context(), build.Answer{Repositories: []build.Repository{{Name: "desk", Path: b.code, Base: "forma/build-1", From: "forma/build-1"}}})
	if err != nil || entries != nil {
		t.Fatal(entries, err) // no unit, no command, no profile
	}
	answer := build.Answer{Repositories: []build.Repository{{Name: "desk", Path: b.code, Base: "forma/build-1", From: "forma/build-1"}},
		Units: []*build.Unit{{Unit: "model", Repository: "desk",
			Evals: []build.Eval{{Method: build.ByCommand, Commands: [][]string{{"true"}}}}}},
		Selected: []string{"model"}}
	answer.Project.Folder = b.d.Folder
	if err := os.Remove(profile.Path(b.d.Folder)); err != nil {
		t.Fatal(err)
	}
	_, need, _, _, err := profiles(t.Context(), answer)
	if err != nil || len(need) != 1 || need[0].Branch != "forma/build-1" {
		t.Fatal(need, err)
	}
}

func TestTheHelpOfBuildSaysWhatIsAskedOfAModelFirst(t *testing.T) {
	b := newBuilds(t)
	code, out := b.run(b.code, "build", "-h")
	if code != ExitOK || strings.Contains(out, "no model is called") || !strings.Contains(out, "only to draft a profile") {
		t.Fatal(code, out)
	}
}

// A commit made while a profile waited for approval: no build starts on it, and
// nothing is drafted again without the person.
func TestAProfileThatWentOutOfDateWhileItWaitedStartsNoBuild(t *testing.T) {
	b := newBuilds(t)
	if err := os.Remove(profile.Path(b.d.Folder)); err != nil {
		t.Fatal(err)
	}
	commit := func(content string) {
		if err := os.WriteFile(filepath.Join(b.code, "Makefile"), []byte(content), 0o600); err != nil {
			t.Error(err)
		}
		for _, args := range [][]string{{"add", "Makefile"}, {"commit", "-q", "-m", "Makefile"}} {
			cmd := exec.Command("git", append([]string{"-C", b.code, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Error(string(out))
			}
		}
	}
	commit("a:\n")
	b.linked.d.Script(func(id string) {
		var in struct {
			Project      string            `json:"project"`
			Env          map[string]string `json:"env"`
			Repositories []unprofiled      `json:"repositories"`
		}
		if json.Unmarshal([]byte(b.linked.d.Input(id)), &in) == nil && len(in.Repositories) > 0 {
			r := in.Repositories[0]
			step := b.steps("assess", b.command().Env, in.Env)
			commit("b:\n")
			step("assess-write", map[string]any{"project": in.Project, "repository": r.Name, "branch": r.Branch, "commit": r.Commit})
		}
		b.linked.d.End(id, "completed", `{"summary":"Done."}`)
	}, nil)
	code, out := b.run(b.code, "build", "app")
	if code != ExitFailed || !strings.Contains(out, "out of date: Makefile changed") || !strings.Contains(out, "no build was started") || len(b.linked.d.Runs()) != 1 {
		t.Fatal(code, out, b.linked.d.Runs())
	}
}

// An amend while a profile waited, with no file changed: the approved profile
// is the branch's, and the build starts.
func TestAnAmendWhileAProfileWaitedStartsTheBuild(t *testing.T) {
	b := newBuilds(t)
	if err := os.Remove(profile.Path(b.d.Folder)); err != nil {
		t.Fatal(err)
	}
	commit := func(content string) {
		if err := os.WriteFile(filepath.Join(b.code, "Makefile"), []byte(content), 0o600); err != nil {
			t.Error(err)
		}
		for _, args := range [][]string{{"add", "Makefile"}, {"commit", "-q", "-m", "Makefile"}} {
			cmd := exec.Command("git", append([]string{"-C", b.code, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Error(string(out))
			}
		}
	}
	commit("a:\n")
	b.linked.d.Script(func(id string) {
		var in struct {
			Project      string            `json:"project"`
			Env          map[string]string `json:"env"`
			Repositories []unprofiled      `json:"repositories"`
		}
		if json.Unmarshal([]byte(b.linked.d.Input(id)), &in) == nil && len(in.Repositories) > 0 {
			r := in.Repositories[0]
			step := b.steps("assess", b.command().Env, in.Env)
			if out, err := exec.Command("git", "-C", b.code, "-c", "user.name=t", "-c", "user.email=t@example.invalid",
				"commit", "-q", "--amend", "-m", "another message").CombinedOutput(); err != nil {
				t.Error(string(out))
			}
			step("assess-write", map[string]any{"project": in.Project, "repository": r.Name, "branch": r.Branch, "commit": r.Commit})
		}
		b.linked.d.End(id, "completed", `{"summary":"Done."}`)
	}, nil)
	code, out := b.run(b.code, "build", "app")
	if code != ExitOK || strings.Contains(out, "no build was started") || len(b.linked.d.Runs()) != 2 {
		t.Fatal(code, out, b.linked.d.Runs())
	}
}

// A build that goes on from a build branch whose number was used before is not
// given the profile of the earlier one, and is told whose it has.
func TestAReusedBuildBranchGetsNoDeadProfile(t *testing.T) {
	b := newBuilds(t)
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", b.code, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(string(out))
		}
		return strings.TrimSpace(string(out))
	}
	main, head := git("symbolic-ref", "--short", "HEAD"), git("rev-parse", "HEAD")
	b.committed("model", "forma/build-1")
	if err := os.Remove(profile.Path(b.d.Folder)); err != nil {
		t.Fatal(err)
	}
	for _, branch := range []string{"forma/build-1", main} {
		if err := profile.Keep(b.d.Folder, profile.Entry{Repository: "desk", Branch: branch, Commit: head, Commands: []profile.Command{}}); err != nil {
			t.Fatal(err)
		}
	}
	answer := build.Answer{Repositories: []build.Repository{{Name: "desk", Path: b.code, Head: head, Base: git("rev-parse", "forma/build-1"), From: "forma/build-1"}},
		Units:    []*build.Unit{{Unit: "model", Repository: "desk", Evals: []build.Eval{{Method: build.ByCommand, Commands: [][]string{{"true"}}}}}},
		Selected: []string{"model"}}
	answer.Project.Folder = b.d.Folder
	found, _, _, notes, err := profiles(t.Context(), answer)
	if err != nil || found["desk"].Branch != main || !strings.Contains(strings.Join(notes, "\n"), "is that of branch "+main) {
		t.Fatal(found, notes, err)
	}
}

// drafting scripts the stand-in daemon: an assessment writes the profile and
// stays open, and a build ends at once. written says that it has.
func (b *builds) drafting(written chan<- struct{}) {
	b.t.Helper()
	b.linked.d.Script(func(id string) {
		var in struct {
			Project      string            `json:"project"`
			Env          map[string]string `json:"env"`
			Repositories []unprofiled      `json:"repositories"`
		}
		if json.Unmarshal([]byte(b.linked.d.Input(id)), &in) != nil || len(in.Repositories) == 0 {
			b.linked.d.End(id, "completed", `{"summary":"Built."}`)
			return
		}
		r := in.Repositories[0]
		step := b.steps("assess", b.command().Env, in.Env)
		of := map[string]any{"project": in.Project, "repository": r.Name, "branch": r.Branch, "commit": r.Commit}
		step("assess-read", of)
		of["commands"] = []profile.Command{{Argv: []string{"true"}}}
		step("assess-check", of)
		step("assess-write", of)
		written <- struct{}{}
	}, nil)
}

// What drafting costs is known when its run has ended: until then no build
// starts, and the start that finds it ended takes it off its limit, once.
func TestAProfileLeftBeforeItsRunEndedIsPaidByTheNextStart(t *testing.T) {
	b := newBuilds(t)
	if err := os.Remove(profile.Path(b.d.Folder)); err != nil {
		t.Fatal(err)
	}
	written := make(chan struct{}, 1)
	b.drafting(written)
	term := faketerm.Start(t, b.command("build", "app", "--max-cost", "4"))
	<-written
	term.Send("q")
	term.Wait("no build was started")
	term.Wait("lgs follow run-1 --stop")
	term.Exit()
	if n := len(b.linked.d.Runs()); n != 1 {
		t.Fatal(n, "runs", term.Text())
	}
	// Asked again while it has not ended: it is joined, and left again.
	term = faketerm.Start(t, b.command("build", "app", "--max-cost", "4"))
	term.Wait("joining it")
	term.Wait("q leave")
	term.Send("q")
	term.Wait("no build was started")
	term.Exit()
	if n := len(b.linked.d.Runs()); n != 1 {
		t.Fatal(n, "runs", term.Text())
	}
	b.linked.d.End("run-1", "completed", `{"summary":"Done.","cost_usd":2.5}`)
	// A limit that what is left of cannot build with starts nothing, and the
	// draft is still owed when it is asked again.
	for range 2 {
		if code, out := b.run(b.code, "build", "app", "--max-cost", "2"); code != ExitFailed || !strings.Contains(out, "drafting the profile cost 2.50 USD of the limit of 2.00") || len(b.linked.d.Runs()) != 1 {
			t.Fatal(code, out, b.linked.d.Runs())
		}
	}
	code, out := b.run(b.code, "build", "app", "--max-cost", "4")
	if code != ExitOK || len(b.linked.d.Runs()) != 2 || b.built("run-2").MaxUSD != 1.5 || !strings.Contains(out, "drafting cost $2.50 of the limit of $4.00: $1.50 is left") {
		t.Fatal(code, out, b.linked.d.Runs())
	}
	// It is paid once.
	if code, out := b.run(b.code, "build", "app", "--max-cost", "4"); code != ExitOK || b.built("run-3").MaxUSD != 4 {
		t.Fatal(code, out, b.built("run-3").MaxUSD)
	}
}

// A Centurion with no pools, which answers --help of a command it does not
// know with its own help and status 0, is refused before anything starts.
func TestACenturionWithoutPoolsIsRefused(t *testing.T) {
	b := newBuilds(t)
	b.write("bin/centurion", `#!/bin/sh
for a; do [ "$a" = --help ] && help=1; done
if [ "$help" ]; then
	case "$1 $2" in
	"delivery start") echo 'Usage: centurion delivery start [OPTIONS] <bundle>' ;;
	*) echo 'Usage: centurion [OPTIONS] <command>' ;;
	esac
	exit 0
fi
exit 2
`, 0o755)
	code, out := b.run(b.code, "build", "app")
	if code != run.ExitOld || !strings.Contains(out, "centurion is too old for this: it has no 'centurion pool list'") || len(b.linked.d.Runs()) != 0 {
		t.Fatal(code, out, b.linked.d.Runs())
	}
}

// A Centurion that refuses the form of lgs's workflows is refused before
// anything starts.
func TestACenturionOfTheEarlierManifestFormIsRefused(t *testing.T) {
	b := newBuilds(t)
	b.write("bin/centurion", `#!/bin/sh
for a; do [ "$a" = --help ] && help=1; done
if [ "$help" ]; then
	case "$1 $2" in
	"delivery start") echo 'Usage: centurion delivery start [OPTIONS] <bundle>' ;;
	"pool list") echo 'Usage: centurion pool list [OPTIONS]' ;;
	*) echo 'Usage: centurion [OPTIONS] <command>' ;;
	esac
	exit 0
fi
exit 2
`, 0o755)
	code, out := b.run(b.code, "build", "app")
	if code != run.ExitOld || !strings.Contains(out, "centurion is too old for this: it has no 'centurion grant carry'") || len(b.linked.d.Runs()) != 0 {
		t.Fatal(code, out, b.linked.d.Runs())
	}
}

// A Centurion that cannot run a project's scripts takes such an entry for a
// file that is not there. It is refused before anything starts, and so before
// anything is paid.
func TestACenturionThatRunsNoScriptIsRefused(t *testing.T) {
	b := newBuilds(t)
	fake, err := os.ReadFile(filepath.Join(b.linked.root, "bin", "centurion"))
	if err != nil {
		t.Fatal(err)
	}
	b.write("bin/centurion", strings.Replace(string(fake), "/dev/null/no is not a directory or an eval file",
		"grant list: a/b:./c is not there; no start is granted it", 1), 0o755)
	code, out := b.run(b.code, "build", "app")
	if code != run.ExitOld || !strings.Contains(out, "centurion is too old for this") || len(b.linked.d.Runs()) != 0 {
		t.Fatal(code, out, b.linked.d.Runs())
	}
}

// A Forma that has no command that changes a design whole is refused before
// anything starts, and so before anything is paid.
func TestAFormaWithoutChangeIsRefused(t *testing.T) {
	b := newBuilds(t)
	if err := os.Rename(b.root+"/bin/forma", b.root+"/bin/forma-new"); err != nil {
		t.Fatal(err)
	}
	b.write("bin/forma", "#!/bin/sh\n[ \"$1\" = change ] && { echo 'forma: unknown command \"change\"' >&2; exit 2; }\nexec '"+b.root+"/bin/forma-new' \"$@\"\n", 0o755)
	code, out := b.run(b.code, "build", "app")
	if code != run.ExitOld || !strings.Contains(out, "forma is too old for this: it has no 'forma change apply'") || len(b.linked.d.Runs()) != 0 {
		t.Fatal(code, out, b.linked.d.Runs())
	}
}

// A daemon that is left running over an update runs the new workflows without
// what they rely on, so nothing is started on it. A run that is open is still
// joined.
func TestADaemonOfAnotherVersionIsRefused(t *testing.T) {
	b := newBuilds(t)
	b.linked.d.Server("centurion 0.4.0")
	code, out := b.run(b.code, "build", "app")
	if code != run.ExitOld || !strings.Contains(out, "lgs stop centurion") || !strings.Contains(out, "centurion 0.4.0") || len(b.linked.d.Runs()) != 0 {
		t.Fatal(code, out, b.linked.d.Runs())
	}

	b.linked.d.Server("centurion 0.5.0")
	term := faketerm.Start(t, b.command("build", "app"))
	term.Wait("q leave")
	term.Send("q")
	term.Exit()
	b.linked.d.Server("centurion 0.4.0")
	term = faketerm.Start(t, b.command("build", "app"))
	term.Wait("joining it")
	term.Wait("q leave")
	term.Send("q")
	term.Exit()
	if n := len(b.linked.d.Runs()); n != 1 {
		t.Fatal(n, "runs", term.Text())
	}
}

// The engine refuses to migrate a database under a running daemon; its words
// are shown, with what to do about it.
func TestTheRefusalToMigrateUnderADaemonIsShown(t *testing.T) {
	const words = "a daemon is serving /h/centurion.db; stop it (serve stop --database /h/centurion.db), then run this again"
	for _, command := range []string{"workflow list", "workflow install"} {
		b := newBuilds(t)
		data, err := os.ReadFile(b.root + "/bin/centurion")
		if err != nil {
			t.Fatal(err)
		}
		b.write("bin/centurion", strings.Replace(string(data), `case "$1 $2" in`, `case "$1 $2" in
"`+command+`") echo '`+words+`' >&2; exit 1 ;;`, 1), 0o755)
		code, out := b.run(b.code, "build", "app")
		if code != run.ExitOld || !strings.Contains(out, words) || !strings.Contains(out, "lgs stop centurion") || len(b.linked.d.Runs()) != 0 {
			t.Error(command, code, out, b.linked.d.Runs())
		}
	}
}

// Joining and stopping an open build need no new manifest, so an older
// Centurion does not stand in their way.
func TestAnOpenBuildIsStoppedWithAnOlderCenturion(t *testing.T) {
	b := newBuilds(t)
	term := faketerm.Start(t, b.command("build", "app"))
	term.Wait("q leave")
	term.Send("q")
	term.Exit()
	b.write("bin/centurion", "#!/bin/sh\necho 'Usage: centurion [OPTIONS] <command>'\n", 0o755)
	code, out := b.run(b.code, "build", "--stop", "app")
	if code != ExitOK || strings.Contains(out, "too old") {
		t.Fatal(code, out)
	}
}
