//go:build darwin || linux

package build

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakeforma"
)

// elsewhere adds a repository that cannot be built from, as a shallow clone.
func (b *bench) elsewhere() {
	b.d.Repositories = append(b.d.Repositories, fakeforma.Repository{Name: "far", Path: filepath.Join(b.root, "far"), Problem: "it is a shallow clone"})
	b.save()
}

// A repository that cannot be read stops the builds that need it, before the
// question, and no other: also not when it holds no unit at all.
func TestARepositoryThatCannotBeRead(t *testing.T) {
	t.Parallel()
	for name, holds := range map[string]bool{"it holds no unit": false, "it holds a unit that is not needed": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			b.elsewhere()
			if holds {
				b.add("shelf")
				b.unit("shelf").Repository = "far"
				b.add("after")
				b.unit("after").Waits = []string{"shelf"}
				b.save()
				got := b.plan("")
				refusedAs(t, got, "repositories")
				if why := got["why"].(string); !strings.Contains(why, "shelf: the repository far cannot be built from: it is a shallow clone") {
					t.Fatal(why)
				}
				refusedAs(t, b.plan("after"), "repositories")
			}
			if got := planned(b.plan("model")); got != "model" {
				t.Fatal(got)
			}
			b.built("model", map[string]string{"model.txt": "m\n"}, `[]`)
			if answer := b.step("record", ""); answer["pass"] != 1.0 {
				t.Fatal(answer)
			}
			b.step("clean", "")
		})
	}
}

// recording gives each command of an eval a script of its own, which notes that
// it ran.
func (b *bench) recording(id string, needs ...string) fakeforma.Eval {
	b.t.Helper()
	script := filepath.Join(b.root, strings.NewReplacer(":", "-").Replace(id)+".sh")
	if err := os.WriteFile(script, []byte("echo '"+script+"' >>'"+filepath.Join(b.root, "ran")+"'\n"), 0o600); err != nil {
		b.t.Fatal(err)
	}
	kind := "invariant"
	if len(needs) > 0 {
		kind = "accept"
	}
	return fakeforma.Eval{ID: id, Kind: kind, Method: ByCommand, Commands: [][]string{{"sh", script}}, Needs: needs}
}

// buildAll runs the steps of the planned units, each writing a file of its name,
// and records.
func (b *bench) buildAll(plan map[string]any) {
	b.t.Helper()
	for _, name := range strings.Fields(strings.ReplaceAll(planned(plan), ",", " ")) {
		b.built(name, map[string]string{name + ".txt": "x\n"}, `[]`)
	}
	b.step("record", "")
	b.step("clean", "")
}

// Every command a build runs is in its question.
func TestEveryCommandThatRunsIsInTheQuestion(t *testing.T) {
	t.Parallel()
	// A feature lands on aa and bb, and bb owns its accept line.
	feature := func(b *bench) {
		line := func(needs string) fakeforma.Eval {
			e := b.recording("FEAT-x:accept:1", needs)
			return e
		}
		b.d.Units, b.d.Nodes = nil, map[string][]string{"aa": {"aa"}}
		b.add("aa", b.recording("LIB-aa:invariant:1"))
		b.add("bb", b.recording("LIB-bb:invariant:1"), line("aa"))
		b.unit("aa").Shared = []fakeforma.Eval{line("bb")}
		b.save()
	}
	for name, design := range map[string]struct {
		make  func(b *bench)
		first []string // nodes built one after another before the one looked at
		stale string
		node  string
	}{
		"a whole project": {make: feature},
		"a part, after the unit that owns the line": {make: feature, first: []string{""}, stale: "aa", node: "aa"},
		"a part of a question that is cut": {make: func(b *bench) {
			feature(b)
			b.add("big", command("LIB-big:invariant:1", "true "+strings.Repeat("a", 13500)))
			b.d.Nodes["big"] = []string{"big"}
			b.save()
		}, first: []string{""}, stale: "aa", node: "aa"},
		"a part, before the unit that owns the line": {make: feature, node: "aa"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			design.make(b)
			for _, node := range design.first {
				plan := b.plan(node)
				if plan["refused"] != nil { // too large as a whole: its parts
					b.buildAll(b.plan("big"))
					plan = b.plan("aa")
					b.buildAll(plan)
					b.buildAll(b.plan("bb"))
					continue
				}
				b.buildAll(plan)
			}
			if design.stale != "" {
				b.unit(design.stale).Key = "k2"
				b.save()
			}
			os.Remove(filepath.Join(b.root, "ran"))
			if name == "a part, before the unit that owns the line" {
				b.d.Nodes["bb"] = []string{"bb"}
				b.save()
			}
			plan := b.plan(design.node)
			summary, ok := plan["summary"].(string)
			if !ok || plan["refused"] != nil {
				t.Fatal(plan)
			}
			b.buildAll(plan)
			ran, err := os.ReadFile(filepath.Join(b.root, "ran"))
			if err != nil {
				t.Fatal(err)
			}
			for _, script := range strings.Fields(string(ran)) {
				want := "  sh " + script + "  (about "
				if name == "a part of a question that is cut" {
					want = "  sh " + script // with no room, how often is left out
				}
				if !strings.Contains(summary, want) {
					t.Errorf("%s ran and is not in the question:\n%.3000s", filepath.Base(script), summary)
				}
			}
		})
	}
}

// What another runner loads while the commands of a record run is kept.
func TestRecordKeepsWhatWasLoadedWhileItRan(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	mark, hold := filepath.Join(b.root, "mark"), filepath.Join(b.root, "hold")
	script := filepath.Join(b.root, "held.sh")
	text := "test -e '" + hold + "' || exit 0\necho x >>'" + mark + "'\nwhile test -e '" + hold + "'; do sleep 0.05; done\n"
	if err := os.WriteFile(script, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	b.d.Units, b.d.Nodes = nil, map[string][]string{}
	b.add("aa", command("LIB-aa:invariant:1", "sh "+script))
	b.add("bb")
	b.add("cc", command("LIB-cc:invariant:1", "false"))
	b.buildAll(map[string]any{"stages": b.plan("aa")["stages"]})
	b.plan("")
	b.built("bb", map[string]string{"bb.txt": "x\n"}, `[]`)
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := b.call("record", map[string]any{"project": "PRJ-app", "graph": b.graph, "branch": b.branch, "only": b.only})
		done <- err
	}()
	appeared(t, mark)
	other := `{"forma":"results","version":1,"graph":"g1","runner":"ci","results":[{"id":"LIB-cc:invariant:1","status":"fail"}]}`
	if err := os.WriteFile(fakeforma.ResultsFile(b.file), []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Remove(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := b.statuses()["LIB-cc:invariant:1"]; got != "fail" {
		t.Fatalf("what another loaded: %q", got)
	}
}

func worktrees(t *testing.T, repository string) int {
	t.Helper()
	return len(strings.Split(gitIn(t, repository, "worktree", "list"), "\n"))
}

// Worktrees are removed also when forma no longer answers for the design.
func TestCleanUpNeedsNoDesign(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.plan("")
	b.built("model", map[string]string{"model.txt": "m\n"}, `[]`)
	b.step("prepare", "search")
	design, err := os.ReadFile(b.file)
	if err != nil {
		t.Fatal(err)
	}
	broken := func() {
		if err := os.WriteFile(b.file, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	broken()
	b.step("clean", "")
	if n := worktrees(t, b.code); n != 1 {
		t.Fatal(n, "worktrees")
	}
	if err := os.WriteFile(b.file, design, 0o600); err != nil {
		t.Fatal(err)
	}
	b.step("prepare", "search")
	broken()
	err = b.tools.Tidy(context.Background(), "PRJ-app")
	if err == nil || !strings.Contains(err.Error(), "were not recorded") || worktrees(t, b.code) != 1 || b.tools.Left("PRJ-app") {
		t.Fatal(err, worktrees(t, b.code))
	}
}

// Tidying a build that was recorded records nothing again.
func TestTidyingWhatWasRecorded(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.plan("")
	b.built("model", map[string]string{"model.txt": "m\n"}, `[]`)
	b.built("search", map[string]string{"search.txt": "s\n"}, searchVerdicts)
	b.step("record", "")
	before, _ := b.loaded()
	if err := b.tools.Tidy(context.Background(), "PRJ-app"); err != nil {
		t.Fatal(err)
	}
	if b.tools.Left("PRJ-app") || worktrees(t, b.code) != 1 {
		t.Fatal("worktrees are left")
	}
	// What Tidy loaded, or did not: the file, with no record of this test's.
	if after, _ := b.loaded(); fmt.Sprint(after) != fmt.Sprint(before) || after[modelID+":invariant:1"] != "pass" {
		t.Fatal(before, after)
	}
}

func TestAUnitNamedLikeAMarker(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.add("model.ready")
	b.plan("")
	first := b.step("prepare", "model")["worktree"].(string)
	b.step("prepare", "model.ready")
	if err := os.WriteFile(filepath.Join(first, "work.txt"), []byte("w\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.step("prepare", "model")
	if _, err := os.Stat(filepath.Join(first, "work.txt")); err != nil {
		t.Fatal("the builder's work was dropped:", err)
	}
}

func TestAStepSaysWhatItWasNotGiven(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	for name, input := range map[string]map[string]any{
		"clean":  {"project": "PRJ-app"},
		"record": {"project": "PRJ-app", "graph": "g1"},
		"commit": {"project": "PRJ-app", "unit": "model", "graph": "g1", "branch": "forma/build-1"},
	} {
		if _, err := b.call(name, input); err == nil || !strings.Contains(err.Error(), "was given no") {
			t.Error(name, err)
		}
	}
}

func TestWhatIsRefusedForTheLimit(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	got, err := b.call("plan", map[string]any{"project": "PRJ-app", "max_cost_usd": 0.1})
	if err != nil {
		t.Fatal(err)
	}
	refusedAs(t, got, "limit")
	if why := got["why"].(string); !strings.Contains(why, "--max-cost that works is 1.05") {
		t.Fatal(why)
	}
}

func TestACommandThatCouldHideIsShownQuoted(t *testing.T) {
	t.Parallel()
	got := shown([]string{"echo", "\u202e\x1b[2Khidden", "plain"})
	if got != `echo "\u202e\x1b[2Khidden" plain` {
		t.Fatal(got)
	}
}

// Every wave keeps units at once, within what a run owns.
func TestStagesOfManyWaves(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ waves, wide, stages, children int }{
		{15, 4, 15, 45}, {16, 4, 16, 48}, {20, 5, 20, 40}, {1, 225, 1, 48}, {61, 2, 41, 41},
	} {
		var waves [][]*Unit
		for w := range c.waves {
			var wave []*Unit
			for i := range c.wide {
				wave = append(wave, &Unit{Unit: strconv.Itoa(w) + "-" + strconv.Itoa(i)})
			}
			waves = append(waves, wave)
		}
		var built []string
		children := 0
		stages := (&step{}).stages(waves)
		for _, stage := range stages {
			children += len(stage)
			for _, batch := range stage {
				for _, u := range batch {
					built = append(built, u.Unit)
				}
			}
		}
		slices.Sort(built)
		if len(slices.Compact(built)) != c.waves*c.wide || len(stages) != c.stages || children != c.children {
			t.Errorf("%d waves of %d: %d stages, %d children", c.waves, c.wide, len(stages), children)
		}
	}
}

// Clean up follows no link: not one a person put in the build's folder, and not
// one an eval's command made.
func TestCleanUpFollowsNoLink(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	other := newRepository(t, filepath.Join(b.root, "other"))
	theirs := func(name string) string {
		dir := filepath.Join(b.root, name)
		gitIn(t, other, "worktree", "add", "-q", "--detach", dir)
		if err := os.WriteFile(filepath.Join(dir, "uncommitted"), []byte("mine\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	put, made, checked, built := theirs("put"), theirs("made"), theirs("checked"), theirs("built")
	// The command runs in check-*/tree of the build's folder.
	script := filepath.Join(b.root, "link.sh")
	if err := os.WriteFile(script, []byte("ln -sfn '"+made+"' ../../unit-made\nmkdir -p ../../check-x\nln -sfn '"+checked+"' ../../check-x/tree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.add("shelf", command("LIB-shelf:invariant:1", "sh "+script))
	b.plan("shelf")
	mine := b.step("prepare", "shelf")["worktree"].(string)
	folder := filepath.Dir(mine)
	if err := os.WriteFile(filepath.Join(mine, "shelf.txt"), []byte("s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	taken := b.step("take", "shelf")
	b.step("check", "shelf", map[string]any{"base": taken["base"], "tree": taken["tree"]})
	if err := os.Symlink(put, filepath.Join(folder, "unit-put")); err != nil {
		t.Fatal(err)
	}
	// Also where a unit's own worktree would be.
	if err := os.Symlink(built, filepath.Join(folder, "unit-model")); err != nil {
		t.Fatal(err)
	}
	b.d.Nodes["model"] = []string{"model"}
	b.step("prepare", "model")
	b.step("clean", "")
	for _, dir := range []string{put, made, checked, built} {
		if _, err := os.Stat(filepath.Join(dir, "uncommitted")); err != nil {
			t.Error("removed through a link:", err)
		}
	}
	if _, err := os.Lstat(folder); !os.IsNotExist(err) || worktrees(t, b.code) != 1 || worktrees(t, other) != 5 {
		t.Error(err, worktrees(t, b.code), worktrees(t, other))
	}
}

// A branch merged after the question, in a repository the build does not use,
// makes no command run that the question did not show.
func TestAMergeElsewhereRunsNothingMore(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	two := newRepository(t, filepath.Join(b.root, "two"))
	b.d.Repositories = append(b.d.Repositories, fakeforma.Repository{Name: "two", Path: two})
	b.add("aa", b.recording("LIB-aa:invariant:1"))
	b.unit("aa").Repository = "two"
	b.save()
	plan := b.plan("aa")
	b.base = plan["repositories"].([]any)[0].(map[string]any)["base"].(string)
	b.built("aa", map[string]string{"aa.txt": "x\n"}, `[]`)
	b.step("record", "")
	b.step("clean", "")
	// The checkout moves on: what is on the branch does not count as built.
	gitIn(t, two, "commit", "-qm", "on", "--allow-empty")
	if err := os.Remove(filepath.Join(b.root, "ran")); err != nil {
		t.Fatal(err)
	}
	plan = b.plan("model")
	if strings.Contains(plan["summary"].(string), "LIB-aa") {
		t.Fatal(plan["summary"])
	}
	b.built("model", map[string]string{"model.txt": "m\n"}, `[]`)
	gitIn(t, two, "merge", "-q", "--no-edit", "forma/build-1")
	b.step("record", "")
	if ran, err := os.ReadFile(filepath.Join(b.root, "ran")); err == nil {
		t.Fatalf("a command ran that was not shown: %s", ran)
	}
}

// A commit made after the build recorded is recorded by tidying.
func TestACommitAfterTheRecordIsRecorded(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.plan("")
	b.built("model", map[string]string{"model.txt": "m\n"}, `[]`)
	search := b.try("search", map[string]string{"search.txt": "s\n"}, searchVerdicts)
	b.step("record", "")
	if made := search.commit(); made["commit"] == nil {
		t.Fatal(made)
	}
	if err := b.tools.Tidy(context.Background(), "PRJ-app"); err != nil {
		t.Fatal(err)
	}
	if got, data := b.loaded(); got[searchID+":invariant:1"] != "pass" {
		t.Fatal(data)
	}
}
