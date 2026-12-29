//go:build darwin || linux

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakehost"
)

// breaks is a blocking finding that the code of unit breaks a line of its spec,
// which the invariant of a part's default eval is.
func breaks(unit, quote string) map[string]any {
	if quote == "" {
		quote = "`test -f " + unit + ".txt` succeeds"
	}
	return map[string]any{"units": []string{unit}, "blocking": true, "title": "Wrong in " + unit, "detail": "It is so.",
		"evidence": []any{map[string]any{"file": unit + ".txt", "what": "its line"}}, "quote": quote, "plan": "PLAN: rewrite the line."}
}

// reviews is the answers of the reviewer, one turn each review: with the
// findings of the list, and after the last of them, the same.
func reviews(each ...[]map[string]any) [][]fakehost.Review {
	var out [][]fakehost.Review
	for _, findings := range each {
		out = append(out, []fakehost.Review{{Findings: findings}})
	}
	return out
}

func found(findings ...map[string]any) []map[string]any { return findings }

// patched writes a unit's file anew.
func patched(units ...string) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, u := range units {
		out[u] = map[string]string{u + ".txt": u + " patched\n"}
	}
	return out
}

// wrapHost keeps every task a model was given, and holds a turn whose task
// matches the shell pattern in root/hold-at.
func (w *world) wrapHost() {
	w.t.Helper()
	host := filepath.Join(w.root, "claude")
	if err := os.Rename(host, host+".real"); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(w.root, "prompts"), 0o700); err != nil {
		w.t.Fatal(err)
	}
	w.write("claude", "#!/bin/sh\nif [ \"$1\" = --version ]; then exec '"+host+".real' \"$@\"; fi\nprompt=$(cat)\n"+
		"printf '%s' \"$prompt\" >>\"$(mktemp '"+w.root+"/prompts/XXXXXXXX')\"\n"+
		"if [ -f '"+w.root+"/hold-at' ]; then case $prompt in *\"$(cat '"+w.root+"/hold-at')\"*)\n"+
		"if rm '"+w.root+"/hold' 2>/dev/null; then echo x >'"+w.root+"/held'; sleep 4; fi ;; esac; fi\n"+
		"printf '%s' \"$prompt\" | '"+host+".real' \"$@\"\n")
	if err := os.Chmod(host, 0o755); err != nil {
		w.t.Fatal(err)
	}
}

// given are the prompts that hold a task of this name.
func (w *world) given(task string) []string {
	w.t.Helper()
	files, err := filepath.Glob(filepath.Join(w.root, "prompts", "*"))
	if err != nil {
		w.t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			w.t.Fatal(err)
		}
		if s := string(data); strings.Contains(s, `"task":"`+task+`"`) {
			out = append(out, s)
		}
	}
	return out
}

// counted writes a script for an eval that counts its runs and checks test.
func (w *world) counted(name, test string) string {
	w.t.Helper()
	w.write(name+".sh", "echo x >>'"+filepath.Join(w.root, name+".runs")+"'\n"+test+"\n")
	return "sh " + filepath.Join(w.root, name+".sh")
}

func (w *world) runs(name string) int {
	data, _ := os.ReadFile(filepath.Join(w.root, name+".runs"))
	return strings.Count(string(data), "x")
}

// message is the message of the latest commit of a unit on any branch.
func (w *world) message(repo, unit string) string {
	w.t.Helper()
	return w.run(repo, "git", "log", "--all", "--topo-order", "-n", "1", "--grep=^Build: "+unit+"$", "--format=%B")
}

// unitsOf is what forma says is built of the project desk on a branch.
func (w *world) unitsOf(repo, branch string) map[string]struct {
	Built struct {
		State   string
		Commit  string
		Results []struct{ ID, Status string }
	}
	Evals []struct{ ID string }
} {
	w.t.Helper()
	tip := strings.TrimSpace(w.run(repo, "git", "rev-parse", branch))
	var answer struct {
		Units []struct {
			Unit  string
			Built struct {
				State   string
				Commit  string
				Results []struct{ ID, Status string }
			}
			Evals []struct{ ID string }
		}
	}
	out := w.forma(repo, "units", "--at", "desk="+tip, "desk")
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		w.t.Fatal(err, out)
	}
	units := map[string]struct {
		Built struct {
			State   string
			Commit  string
			Results []struct{ ID, Status string }
		}
		Evals []struct{ ID string }
	}{}
	for _, u := range answer.Units {
		entry := units[u.Unit]
		entry.Built, entry.Evals = u.Built, u.Evals
		units[u.Unit] = entry
	}
	return units
}

// A unit whose code breaks a line of its spec, which its evals do not see, is
// found by the review, patched once and reviewed again, with one question. The
// patch is one more commit of the unit, with the finding and every eval.
func TestAFindingIsPatchedAndReviewedAgain(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Patch: patched("shelf.model"),
		Reviews: reviews(found(breaks("shelf.model", "")), found())})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	term := w.begin(repo)
	says(t, term, "at most 2 rounds", "A round is typically")
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "Fix round 1:", "Patched shelf.model", `for "Wrong in shelf.model"`, "Review: no blocking finding.")
	if strings.Contains(flat(term.Text()), "Fix round 2") || strings.Count(flat(term.Text()), "Approve to start") > 1 {
		t.Error(term.Text())
	}
	if got := w.commits(repo); got != "shelf.model shelf.model" {
		t.Fatal(got)
	}
	message := w.message(repo, "shelf.model")
	if !strings.HasSuffix(strings.TrimRight(message, "\n"), `Forma-Finding: "Wrong in shelf.model"`) {
		t.Error(message)
	}
	unit := w.unitsOf(repo, "forma/build-1")["shelf.model"]
	tip := strings.TrimSpace(w.run(repo, "git", "rev-parse", "forma/build-1"))
	if unit.Built.State != "built" || unit.Built.Commit != tip || len(unit.Built.Results) != len(unit.Evals) || len(unit.Evals) == 0 {
		t.Errorf("%+v at %s", unit, tip)
	}
	// The builder of the patch had the code as it was, the line and the plan.
	given := w.given("patch")
	if len(given) != 1 {
		t.Fatal(len(given), "turns of a patch")
	}
	for _, want := range []string{`"content":"shelf.model\n"`, "PLAN: rewrite the line.", "`test -f shelf.model.txt` succeeds"} {
		if !strings.Contains(given[0], want) {
			t.Error("the patch was not given", want, "\n", given[0])
		}
	}
	if len(w.given("review")) != 2 || len(w.given("gives")) != 0 {
		t.Error(len(w.given("review")), "reviews,", len(w.given("gives")), "questions of what it gives")
	}
	got := w.result(repo)
	if !got.Review.Ready || len(got.Rounds) != 1 || len(got.Rounds[0].Fixed) != 1 || got.Rounds[0].Fixed[0].Unit != "shelf.model" {
		t.Errorf("%+v", got)
	}
	w.noWorktrees(repo)
	if out := w.run(repo, w.lgs, "build"); !strings.Contains(out, "their branch was reviewed") {
		t.Error(out)
	}
}

// What does not quote a line of the unit's spec reaches no builder.
func TestAFindingWithAQuoteThatIsNotInTheSpec(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Reviews: reviews(found(breaks("shelf.model", "A shelf holds no books at all.")))})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "about the design: shelf.model", "the quoted line is not in the spec", "not ready to merge")
	if len(w.given("patch")) != 0 || len(w.given("review")) != 1 || w.commits(repo) != "shelf.model" {
		t.Fatal(len(w.given("patch")), len(w.given("review")), w.commits(repo))
	}
}

// The units that require a patched one have their evals run again only when the
// patch changed what it gives, and one that then fails is patched itself.
func TestWhatRequiresAPatchedUnit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, gives string
		breaks      bool
	}{
		{name: "it gives the same", gives: "no"},
		{name: "it gives something else", gives: "yes"},
		{name: "not sure", gives: "unsure"},
		{name: "and what requires it fails", gives: "yes", breaks: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			changes := patched("shelf.model")
			changes["shelf.search"] = map[string]string{"shelf.search.txt": "search patched\n"}
			w := newInstall(t, fakehost.Replies{Patch: changes, Gives: map[string]string{"shelf.model": c.gives},
				Reviews: reviews(found(breaks("shelf.model", "")), found())})
			// With breaks, what search needs of the model is gone once it is patched.
			test := "test -f shelf.search.txt"
			if c.breaks {
				test += " && { ! grep -q patched shelf.model.txt || grep -q patched shelf.search.txt; }"
			}
			search := w.counted("search", test)
			_, repo := w.shelf(part{name: "model"}, part{name: "search", requires: "model", command: search})
			w.wrapHost()
			term := w.begin(repo)
			approve(term)
			finished(t, term, "Built: shelf.model")
			says(t, term, "Review: no blocking finding.")
			if len(w.given("gives")) != 1 {
				t.Fatal(len(w.given("gives")), "questions of what it gives")
			}
			for _, want := range []string{`"before":"shelf.model\n"`, `"after":"shelf.model patched\n"`} {
				if !strings.Contains(w.given("gives")[0], want) {
					t.Error("the judge was not given", want, w.given("gives")[0])
				}
			}
			got := w.result(repo)
			// The build runs it, and the last step after the patch; a change
			// runs it once more, and a patch of it that try and its own.
			commits, runs, did := "shelf.model shelf.search shelf.model", w.runs("search"), ""
			if len(got.Rounds) == 1 && len(got.Rounds[0].Requiring) == 1 {
				did = got.Rounds[0].Requiring[0].Did
			}
			switch {
			case c.gives == "no":
				says(t, term, "What shelf.model gives to others did not change.")
				if did != "" {
					t.Errorf("%+v", got.Rounds)
				}
				if runs != 2 {
					t.Error(runs, "runs of the eval of search")
				}
			case c.breaks:
				commits = "shelf.search " + commits
				says(t, term, "shelf.search requires shelf.model, which changed: patched")
				// The build, the check after the patch and that of its own patch.
				if did != "patched" || runs != 3 {
					t.Error(did, runs)
				}
			default:
				says(t, term, "shelf.search requires shelf.model, which changed: its evals pass")
				if did != "its evals pass" || runs != 3 {
					t.Error(did, runs)
				}
			}
			if got := w.commits(repo); got != commits {
				t.Fatal(got, "want", commits)
			}
			if !got.Review.Ready {
				t.Errorf("%+v", got)
			}
			w.noWorktrees(repo)
		})
	}
}

// A builder that says the finding is wrong leaves the unit as it is, and a
// patch that fails its evals does too.
func TestAPatchThatIsNotMade(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		replies fakehost.Replies
		why     string
		turns   int
	}{
		"the builder says it is wrong": {
			replies: fakehost.Replies{Wrong: map[string]string{"shelf.model": "The line holds."}},
			why:     "the builder says the finding or its plan is wrong: The line holds.", turns: 1},
		"it fails its evals": {
			replies: fakehost.Replies{Patch: map[string]map[string]string{"shelf.model": {"bad.txt": "x\n"}}},
			why:     "bad.txt", turns: 3},
		"it changes nothing": {
			replies: fakehost.Replies{},
			why:     "the patch changed nothing", turns: 3},
	} {
		t.Run(name, func(t *testing.T) {
			c.replies.Reviews = reviews(found(breaks("shelf.model", "`test ! -e bad.txt` succeeds")))
			w := newInstall(t, c.replies)
			_, repo := w.shelf(part{name: "model", command: "test ! -e bad.txt"})
			w.wrapHost()
			term := w.begin(repo)
			approve(term)
			finished(t, term, "Built: shelf.model")
			says(t, term, "Not fixed in shelf.model", "not ready to merge", "1 blocking finding")
			if !strings.Contains(flat(term.Text()), c.why) && !strings.Contains(w.result(repo).Rounds[0].NotFixed[0].Why, c.why) {
				t.Errorf("no %q in\n%s", c.why, term.Text())
			}
			if len(w.given("patch")) != c.turns || len(w.given("review")) != 1 || w.commits(repo) != "shelf.model" {
				t.Fatal(len(w.given("patch")), len(w.given("review")), w.commits(repo))
			}
			w.noWorktrees(repo)
		})
	}
}

// Fixing ends after two rounds, says what is left and keeps every commit.
func TestFixingEndsAfterTwoRounds(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Patch: map[string]map[string]string{"shelf.model": {"shelf.model.txt": "patch {n}\n"}},
		Reviews: reviews(found(breaks("shelf.model", "")))})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "Fix round 1:", "Fix round 2:", "not ready to merge: 1 blocking finding")
	if strings.Contains(flat(term.Text()), "Fix round 3") {
		t.Error(term.Text())
	}
	if got := w.commits(repo); got != "shelf.model shelf.model shelf.model" || len(w.given("review")) != 3 {
		t.Error(got, len(w.given("review")), "reviews")
	}
	w.noWorktrees(repo)
}

// A round is not started when what is left does not pay for a patch and the
// review after it.
func TestNoRoundWithoutTheMoneyForItsReview(t *testing.T) {
	w := newInstall(t, fakehost.Replies{BuildUSD: 0.14, Patch: patched("shelf.model"), Reviews: reviews(found(breaks("shelf.model", "")))})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	term := w.begin(repo, "--max-cost", "1.30")
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "No round of fixing was started", "1 blocking finding")
	if len(w.given("patch")) != 0 || w.commits(repo) != "shelf.model" {
		t.Fatal(len(w.given("patch")), w.commits(repo))
	}
}

// A limit that pays for two patches of three and the review after it patches the
// first ones, and a limit that pays for none patches nothing and says the least that
// works.
func TestALowLimitPatchesFewerUnits(t *testing.T) {
	w := newInstall(t, fakehost.Replies{BuildUSD: 0.02, Patch: patched("shelf.a", "shelf.b", "shelf.c"),
		Reviews: reviews(found(breaks("shelf.a", ""), breaks("shelf.b", ""), breaks("shelf.c", "")), found(breaks("shelf.c", "")))})
	_, repo := w.shelf(part{name: "a"}, part{name: "b"}, part{name: "c"})
	w.wrapHost()
	// 0.08 is spent on the units and the review: 0.14 is left for patches, the
	// review's 1 USD held back, which is two turns of 0.05 and not three.
	term := w.begin(repo, "--max-cost", "1.22")
	approve(term)
	finished(t, term, "Built: shelf.a")
	says(t, term, "Patched shelf.a", "Patched shelf.b", "Not fixed in shelf.c", "the cost limit is reached")
	if got := len(w.given("patch")); got != 2 {
		t.Fatal(got, "patches")
	}
	out, code := w.lgsIn(repo, "build", "--max-cost", "1.04").CombinedOutput()
	if code == nil || !strings.Contains(string(out), "--max-cost that works is 1.05") {
		t.Fatal(code, string(out))
	}
}

// With nothing to build, lgs build fixes what the recorded review found, after
// its question and without paying for that review again, on a new branch that
// is made only for a fix.
func TestFixingFromARecordedReview(t *testing.T) {
	w := newInstall(t, fakehost.Replies{BuildUSD: 0.14, Patch: patched("shelf.model"),
		Reviews: reviews(found(breaks("shelf.model", "")), found())})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	term := w.begin(repo, "--max-cost", "1.30")
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "No round of fixing was started")
	refs := w.refsOf(repo)
	term = w.begin(repo)
	says(t, term, "Fix what the review of desk found", "forma/build-2", `shelf.model: "Wrong in shelf.model"`,
		"test -f shelf.model.txt")
	if w.refsOf(repo) != refs || len(w.given("patch")) != 0 {
		t.Fatal("something ran before the answer")
	}
	approve(term)
	finished(t, term, "Fixed and reviewed. Nothing was built now.")
	says(t, term, "Patched shelf.model", "Review: no blocking finding.", "branch forma/build-2 of desk")
	if got := len(w.given("review")); got != 2 {
		t.Error(got, "turns of a reviewer: the recorded review was made again")
	}
	if got := w.run(repo, "git", "log", "--format=%s", "forma/build-2"); strings.Count(got, "Build: shelf.model") != 2 {
		t.Error(got)
	}
	if out := w.run(repo, w.lgs, "build"); !strings.Contains(out, "their branch was reviewed") {
		t.Error(out)
	}
	w.noWorktrees(repo)
}

// A run that fixes nothing makes no branch.
func TestNoBranchWithoutAFix(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Wrong: map[string]string{"shelf.model": "The line holds."},
		Reviews: reviews(found(breaks("shelf.model", "")))})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	refs := w.refsOf(repo)
	term = w.begin(repo)
	says(t, term, "Fix what the review of desk found")
	approve(term)
	finished(t, term, "The recorded review stands.")
	says(t, term, "Not fixed in shelf.model", "1 blocking finding")
	if w.refsOf(repo) != refs || len(w.given("review")) != 1 {
		t.Error(w.refsOf(repo), len(w.given("review")))
	}
	w.noWorktrees(repo)
}

// Stopping a build in a patch or in the review after it, or the daemon dying
// there, loses no commit, and lgs build goes on without paying again for the
// review that was recorded.
func TestAFixThatIsCutShort(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, at, how string
	}{
		{"stopped in a patch", `"task":"patch"`, "stop"},
		{"the daemon dies in a patch", `"task":"patch"`, "kill"},
		{"stopped in the second review", `patched`, "stop"},
		{"the daemon dies in the second review", `patched`, "kill"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newInstall(t, fakehost.Replies{Patch: patched("shelf.model"),
				Reviews: reviews(found(breaks("shelf.model", "")), found())})
			_, repo := w.shelf(part{name: "model"})
			w.wrapHost()
			at := c.at
			if at == "patched" {
				// The review after the patch is the one whose diff holds it.
				at = "+shelf.model patched"
			}
			w.write("hold-at", at)
			term := w.begin(repo)
			w.arm()
			approve(term)
			w.held()
			want := "shelf.model shelf.model"
			if c.how == "kill" {
				w.killDaemon()
				finished(t, term, "Built: shelf.model")
			} else {
				w.run(repo, w.lgs, "build", "--stop")
				term.Exit()
				if c.at != "patched" {
					if got := w.commits(repo); got != "shelf.model" {
						t.Fatal(got)
					}
					// The review is recorded, and its finding still to fix.
					term = w.begin(repo)
					says(t, term, "Fix what the review of desk found")
				} else {
					term = w.begin(repo)
					says(t, term, "Review what is built of desk")
				}
				approve(term)
				finished(t, term, "Nothing was built now.")
			}
			says(t, term, "Review: no blocking finding.")
			if got := w.commits(repo); got != want {
				t.Fatal(got)
			}
			// The first review was paid for once; one that was cut off again.
			if n := len(w.given("review")); n < 2 || n > 3 {
				t.Error(n, "turns of a reviewer")
			}
			w.noWorktrees(repo)
		})
	}
}

// addPart adds a unit to the design that shelf made, at place at.
func (w *world) addPart(folder string, at int, name string) {
	w.t.Helper()
	w.node(folder, partID(at), "library", name, deskSystem, map[string]any{"intent": "It is " + name + ".",
		"pattern": map[string]any{"name": "plain", "version": "1"}, "exposes": []any{map[string]any{"names": []string{name}}},
		"invariants": []string{"`test -f shelf." + name + ".txt` succeeds"}})
	w.commitDesign(folder)
}

// A review of a part of a branch, as of what was built on a checked-out build,
// does not count for the whole: the question says that it cannot end in ready,
// and from the commit the branch started from it is reviewed again.
func TestAPartialReviewDoesNotCountForTheWhole(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	folder, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	start := strings.TrimSpace(w.run(repo, "git", "rev-parse", "--abbrev-ref", "HEAD"))
	term := w.begin(repo)
	if strings.Contains(flat(term.Text()), "cannot end in ready") {
		t.Error(term.Text())
	}
	approve(term)
	finished(t, term, "Built: shelf.model")
	w.run(repo, "git", "checkout", "-q", "forma/build-1")
	w.addPart(folder, 1, "clock")
	term = w.begin(repo)
	says(t, term, "The review cannot end in ready: desk: its build branch is checked out")
	approve(term)
	finished(t, term, "Built: shelf.clock")
	says(t, term, "not ready to merge")
	w.run(repo, "git", "checkout", "-q", start)
	term = w.begin(repo)
	says(t, term, "Review what is built of desk")
	approve(term)
	finished(t, term, "Reviewed what was built.")
	says(t, term, "Review: no blocking finding.")
}

// A review of an earlier design is not one of this design: lgs build says so,
// with the units it no longer has, and offers a new review.
func TestARecordedReviewOfAnEarlierDesign(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	folder, repo := w.shelf(part{name: "model"}, part{name: "clock"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: ")
	if err := os.RemoveAll(filepath.Join(folder, "graph", partID(1))); err != nil {
		t.Fatal(err)
	}
	w.commitDesign(folder)
	term = w.begin(repo)
	says(t, term, "the review was of an earlier design, and the design no longer has shelf.clock", "Review what is built of desk")
	approve(term)
	finished(t, term, "Reviewed what was built.")
	if len(w.given("review")) != 2 {
		t.Error(len(w.given("review")), "turns of a reviewer")
	}
}
