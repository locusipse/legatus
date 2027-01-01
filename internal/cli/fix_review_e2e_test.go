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

// aboutDesign is a blocking finding about the design, which nothing patches.
func aboutDesign(unit string) map[string]any {
	return map[string]any{"units": []string{unit}, "blocking": true, "title": "The design is silent", "detail": "It is so.",
		"evidence": []any{}, "quote": "", "plan": ""}
}

func (w *world) replies(r fakehost.Replies) {
	w.t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		w.t.Fatal(err)
	}
	w.write("replies.json", string(data))
}

// A blocking finding that no patch answers stays, whatever the next review
// says, and the next reviewer and the next lgs build are told of it.
func TestABlockingFindingAboutTheDesignStays(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Patch: patched("shelf.model"),
		Reviews: reviews(found(breaks("shelf.model", ""), aboutDesign("shelf.clock")), found())})
	_, repo := w.shelf(part{name: "model"}, part{name: "clock"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.clock")
	says(t, term, "Patched shelf.model", "not ready to merge: 1 blocking finding", "The design is silent")
	given := w.given("review")
	told := 0
	for _, prompt := range given {
		if strings.Contains(prompt, `"open_findings"`) && strings.Contains(prompt, "The design is silent") {
			told++
		}
	}
	if len(given) != 2 || told != 1 {
		t.Error(len(given), "reviews,", told, "told of what is open")
	}
	if got := w.result(repo).Review; got.Ready {
		t.Errorf("%+v", got)
	}
	out, err := w.lgsIn(repo, "build").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "open question: the-design-is-silent-") {
		t.Error(err, string(out))
	}
}

// A finding whose patch was declined stays too, and the next question names it
// with the reason before it is tried again.
func TestADeclinedFindingStays(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Patch: patched("shelf.model"), Wrong: map[string]string{"shelf.clock": "The line holds."},
		Reviews: reviews(found(breaks("shelf.model", ""), breaks("shelf.clock", "")), found())})
	_, repo := w.shelf(part{name: "model"}, part{name: "clock"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf")
	says(t, term, "Patched shelf.model", "not ready to merge: 1 blocking finding", "Wrong in shelf.clock")
	if got := w.result(repo).Review; got.Ready {
		t.Errorf("%+v", got)
	}
	term = w.begin(repo)
	says(t, term, "To be patched", "Wrong in shelf.clock", "tried before", "The line holds.")
	decide(term, false, "")
	term.Exit()
}

// The same when nothing at all could be patched: the reason is kept.
func TestARoundThatPatchesNothingKeepsItsReasons(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Wrong: map[string]string{"shelf.model": "The line holds."},
		Reviews: reviews(found(breaks("shelf.model", "")))})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	term = w.begin(repo)
	says(t, term, "tried before", "The line holds.")
	decide(term, false, "")
	term.Exit()
}

// A commit made while the question waits gets no verdict of a review that never
// read it.
func TestACommitAtTheQuestionOfARecordedReview(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(
		part{name: "model", command: "test ! -e shelf.search.txt -o -e " + w.root + "/tool"},
		part{name: "search", requires: "model"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	w.write("tool", "")
	term = w.begin(repo)
	says(t, term, "Check the evals of desk again")
	tmp := filepath.Join(w.root, "person")
	w.run(repo, "git", "worktree", "add", "-q", tmp, "forma/build-1")
	w.write("person/unread.txt", "nobody read this\n")
	w.run(tmp, "git", "add", "unread.txt")
	w.run(tmp, "git", "commit", "-q", "-m", "by hand")
	w.run(repo, "git", "worktree", "remove", tmp)
	approve(term)
	finished(t, term, "Nothing was built now")
	says(t, term, "the branch changed since its review", "not ready to merge")
	if got := w.result(repo).Review; got.Ready || got.Reviewed {
		t.Errorf("%+v", got)
	}
	term = w.begin(repo)
	says(t, term, "Review what is built of desk")
	decide(term, false, "")
	term.Exit()
}

// The money for the next review is held back also when fixing goes on from a
// recorded one.
func TestTheHoldFromARecordedReview(t *testing.T) {
	all := found(breaks("shelf.a", ""), breaks("shelf.b", ""), breaks("shelf.c", ""))
	w := newInstall(t, fakehost.Replies{Reviews: reviews(all),
		Wrong: map[string]string{"shelf.a": "no", "shelf.b": "no", "shelf.c": "no"}})
	_, repo := w.shelf(part{name: "a"}, part{name: "b"}, part{name: "c"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.a")
	// A unit left out would be built by the next run, which is to patch only.
	if strings.Contains(term.Text(), "Failed: ") {
		t.Fatal(term.Text())
	}
	declined := len(w.given("patch"))
	w.replies(fakehost.Replies{BuildUSD: 0.02, Patch: patched("shelf.a", "shelf.b", "shelf.c"), Reviews: reviews(found())})
	// 0.14 is left for patches: two turns of 0.05 and not three.
	term = w.begin(repo, "--max-cost", "1.14")
	approve(term)
	finished(t, term, "Nothing was built now")
	says(t, term, "Patched shelf.a", "Patched shelf.b", "Not fixed in shelf.c", "the cost limit is reached")
	if got := len(w.given("patch")) - declined; got != 2 {
		t.Error(got, "patches")
	}
}

// A run that stops between a patch and what requires the unit leaves that to
// the next run, which does it before the branch can be ready.
func TestDependentsAreCheckedByTheNextRun(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Gives: map[string]string{"shelf.model": "yes"}, Patch: patched("shelf.model"),
		Reviews: reviews(found(breaks("shelf.model", "")), found())})
	_, repo := w.desk()
	w.wrapHost()
	w.write("hold-at", `"task":"gives"`)
	term := w.begin(repo)
	w.arm()
	approve(term)
	w.held()
	w.run(repo, w.lgs, "build", "--stop")
	term.Exit()
	term = w.begin(repo)
	says(t, term, "not followed up", "shelf.search")
	approve(term)
	finished(t, term, "Nothing was built now")
	says(t, term, "shelf.search requires shelf.model, which changed: its evals pass")
	if got := w.result(repo).Review; !got.Ready {
		t.Errorf("%+v", got)
	}
	if out := w.run(repo, w.lgs, "build"); !strings.Contains(out, "their branch was reviewed") {
		t.Error(out)
	}
}

// What the cost limit left unchecked is checked by the next run: it does not
// keep the branch from being ready for good.
func TestAnUncheckedDependentIsNotStuck(t *testing.T) {
	w := newInstall(t, fakehost.Replies{BuildUSD: 0.05, Gives: map[string]string{"shelf.model": "yes"},
		Patch: patched("shelf.model"), Reviews: reviews(found(breaks("shelf.model", "")), found())})
	_, repo := w.desk()
	w.wrapHost()
	term := w.begin(repo, "--max-cost", "1.44")
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "not checked", "not ready to merge", "was not checked, or does not pass")
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Nothing was built now")
	if got := w.result(repo).Review; !got.Ready {
		t.Errorf("%+v\n%s", got, term.Text())
	}
}

// A builder's long reason is cut at a character.
func TestALongReasonOfSeveralBytes(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Wrong: map[string]string{"shelf.model": strings.Repeat("a", 1999) + "é is so"},
		Reviews: reviews(found(breaks("shelf.model", "")))})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "Not fixed in shelf.model", "the builder says the finding or its plan is wrong: aaaa")
	if strings.Contains(flat(term.Text()), "its run ended") || len(w.given("review")) != 1 {
		t.Error(len(w.given("review")), term.Text())
	}
}

// What a judge said of a patch that was thrown away is not said of the code
// that stayed.
func TestTheVerdictsOfAThrownAwayPatch(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Patch: map[string]map[string]string{"shelf.model": {"shelf.model.txt": "patched\n"},
		"shelf.search": {"s.txt": "BROKEN\n"}},
		Reviews: reviews(found(breaks("shelf.model", ""), breaks("shelf.search", "Search never writes.")), found())})
	_, repo := w.desk()
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "Not fixed in shelf.search", "0 fail")
	if strings.Contains(flat(term.Text()), "does not pass on the final code") {
		t.Error(term.Text())
	}
}

// A judge's turn that is lost in the check of a dependent says nothing about
// its code: no builder is asked, and the next run finishes the check.
func TestALostJudgeInTheCheckOfADependent(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Gives: map[string]string{"shelf.model": "yes"}, Patch: patched("shelf.model", "shelf.search"),
		Reviews: reviews(found(breaks("shelf.model", "")), found())})
	_, repo := w.desk()
	w.wrapHost()
	// From the question what the model gives on, no judge of search answers.
	host, err := os.ReadFile(filepath.Join(w.root, "claude"))
	if err != nil {
		t.Fatal(err)
	}
	w.write("claude", strings.Replace(string(host), "prompt=$(cat)\n", "prompt=$(cat)\n"+
		"case $prompt in *'\"task\":\"gives\"'*) [ -f '"+w.root+"/heard' ] || { echo >'"+w.root+"/heard'; echo >'"+w.root+"/lost'; } ;;\n"+
		"*'\"task\":\"judge\",\"unit\":\"shelf.search\"'*) if [ -f '"+w.root+"/lost' ]; then echo x >>'"+w.root+"/unheard'; exit 1; fi ;; esac\n", 1))
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "shelf.search requires shelf.model, which changed: not checked", "not ready to merge")
	for _, prompt := range w.given("patch") {
		if strings.Contains(prompt, `"unit":"shelf.search"`) {
			t.Error("a builder was asked to change shelf.search")
		}
	}
	if err := os.Remove(filepath.Join(w.root, "lost")); err != nil {
		t.Fatal(err)
	}
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Nothing was built now")
	if got := w.result(repo).Review; !got.Ready {
		t.Errorf("%+v\n%s", got, term.Text())
	}
}

// A branch that a person checked out is said so before a patch is paid for.
func TestABranchCheckedOutBeforeAPatch(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Patch: patched("shelf.model"), Reviews: reviews(found(breaks("shelf.model", "")), found())})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	w.write("hold-at", `"task":"review"`)
	term := w.begin(repo)
	w.arm()
	approve(term)
	w.held()
	w.run(repo, "git", "checkout", "-q", "forma/build-1")
	finished(t, term, "Built: shelf.model")
	says(t, term, "is checked out")
	if got := len(w.given("patch")); got != 0 {
		t.Error(got, "turns of a patch")
	}
}
