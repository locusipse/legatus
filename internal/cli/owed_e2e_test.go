//go:build darwin || linux

package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakehost"
)

// atHost runs shell lines before the stand-in answers: they see the prompt.
func (w *world) atHost(lines string) {
	w.t.Helper()
	host, err := os.ReadFile(filepath.Join(w.root, "claude"))
	if err != nil {
		w.t.Fatal(err)
	}
	w.write("claude", strings.Replace(string(host), "prompt=$(cat)\n", "prompt=$(cat)\nroot='"+w.root+"'\n"+lines+"\n", 1))
}

// A finding that is still open when the review after a patch is lost is open
// for the next run, and its reviewer is told of it.
func TestWhatStaysOpenIsOpenInTheNextRun(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Patch: patched("shelf.model"), Reviews: [][]fakehost.Review{
		{{Findings: found(breaks("shelf.model", ""), aboutDesign("shelf.model"))}}, {{Fails: fakehost.FailsShape}}, {{}}}})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "The design is silent")
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Nothing was built now")
	says(t, term, "The design is silent", "not ready to merge: 1 blocking finding")
	if got := w.result(repo).Review; got.Ready || !got.Reviewed {
		t.Errorf("%+v", got)
	}
	told := 0
	for _, prompt := range w.given("review") {
		told += strings.Count(prompt, `"open_findings"`)
	}
	if told != 2 {
		t.Error(told, "reviews told of what is open")
	}
}

// A person's commit while the question of a fix waits: nothing is patched from
// the review of other commits.
func TestACommitAtTheQuestionOfAFix(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Wrong: map[string]string{"shelf.model": "no"}, Reviews: reviews(found(breaks("shelf.model", "")))})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	before := len(w.given("patch"))
	w.replies(fakehost.Replies{Patch: patched("shelf.model"), Reviews: reviews(found())})
	term = w.begin(repo)
	tmp := filepath.Join(w.root, "person")
	w.run(repo, "git", "worktree", "add", "-q", tmp, "forma/build-1")
	w.write("person/mine.txt", "by hand\n")
	w.run(tmp, "git", "add", "mine.txt")
	w.run(tmp, "git", "commit", "-q", "-m", "by hand")
	w.run(repo, "git", "worktree", "remove", tmp)
	approve(term)
	finished(t, term, "Nothing was built now")
	says(t, term, "the branch changed since its review")
	if got := w.result(repo).Review; got.Ready || got.Reviewed || len(w.given("patch")) != before {
		t.Errorf("%+v, %d patches", got, len(w.given("patch"))-before)
	}
	// The next run reviews, asks of the open finding by name, and keeps it.
	declined := map[string]string{"shelf.model": "no"}
	w.replies(fakehost.Replies{Wrong: declined, Reviews: reviews(found())})
	term = w.begin(repo)
	says(t, term, "Review what is built of desk")
	approve(term)
	finished(t, term, "Nothing was built now")
	if !slices.ContainsFunc(w.given("review"), func(p string) bool { return strings.Contains(p, `"changed":true`) }) {
		t.Error("the reviewer was not asked of the open finding")
	}
	if got := w.result(repo).Review; got.Ready {
		t.Errorf("not said to be gone: %+v", got)
	}
	// A person mends it, and the reviewer, asked by name, says that it is gone.
	w.run(repo, "git", "worktree", "add", "-q", tmp, "forma/build-1")
	w.write("person/shelf.model.txt", "mended\n")
	w.run(tmp, "git", "commit", "-q", "-am", "mended by hand")
	w.run(repo, "git", "worktree", "remove", tmp)
	w.replies(fakehost.Replies{Wrong: declined, Reviews: [][]fakehost.Review{{{Gone: []string{"Wrong in shelf.model"}}}}})
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Nothing was built now")
	if got := w.result(repo).Review; !got.Ready {
		t.Errorf("%+v", got)
	}
}

// A patch that two rounds later is still not followed up stays owed: b requires
// a and x, its judge is lost when a is patched, and x gives the same.
func TestAPatchStaysOwedThroughTwoRounds(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Gives: map[string]string{"shelf.a": "yes", "shelf.x": "no"}, Patch: patched("shelf.a", "shelf.x"),
		Reviews: reviews(found(breaks("shelf.a", "")), found(breaks("shelf.x", "")), found())})
	folder, repo := w.shelf(part{name: "a"}, part{name: "x"})
	requires := func(at int, name string) any {
		return map[string]any{"node": partID(at), "uses": []any{map[string]any{"name": name}}}
	}
	w.node(folder, partID(2), "library", "b", deskSystem, map[string]any{"intent": "It is b.",
		"pattern": map[string]any{"name": "plain", "version": "1"}, "exposes": []any{map[string]any{"names": []string{"b"}}},
		"invariants": []string{"It never writes a file."}, "requires": []any{requires(0, "a"), requires(1, "x")}})
	w.commitDesign(folder)
	w.wrapHost()
	w.atHost(`case $prompt in *'"task":"gives"'*) [ -f "$root/heard" ] || { echo >"$root/heard"; echo >"$root/lost"; } ;;
*'"task":"judge","unit":"shelf.b"'*) if [ -f "$root/lost" ]; then exit 1; fi ;; esac`)
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.a")
	says(t, term, "not ready to merge")
	os.Remove(filepath.Join(w.root, "lost"))
	judged := func() (n int) {
		for _, p := range w.given("judge") {
			if strings.Contains(p, `"unit":"shelf.b"`) {
				n++
			}
		}
		return n
	}
	before := judged()
	term = w.begin(repo)
	says(t, term, "A patch of shelf.a was not followed up")
	approve(term)
	finished(t, term, "Nothing was built now")
	if got := w.result(repo).Review; !got.Ready || judged() == before {
		t.Errorf("%+v, b judged %d times", got, judged()-before)
	}
}

// What a patch is known to give is not asked again, so another answer cannot
// drop a dependent that failed.
func TestAFailedDependentIsNotForgotten(t *testing.T) {
	replies := fakehost.Replies{Gives: map[string]string{"shelf.model": "yes"}, Patch: patched("shelf.model"),
		Reviews: reviews(found(breaks("shelf.model", "")), found())}
	w := newInstall(t, replies)
	_, repo := w.desk()
	w.wrapHost()
	// From the patch on, what search's judge is given holds what it fails.
	w.atHost(`case $prompt in *'"task":"gives"'*) echo >"$root/bad" ;;
*'"task":"judge","unit":"shelf.search"'*) if [ -f "$root/bad" ]; then prompt=$(printf '%s' "$prompt" | sed 's/"opened":\[/"opened":[{"path":"a","content":"BROKEN"},/; s/},\]/}]/'); fi ;; esac`)
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "not ready to merge")
	replies.Gives = nil
	w.replies(replies)
	asked, judged := len(w.given("gives")), len(w.given("judge"))
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Nothing was built now")
	says(t, term, "not ready to merge")
	if got := w.result(repo).Review; got.Ready || len(w.given("gives")) != asked || len(w.given("judge")) == judged {
		t.Errorf("%+v, asked %d more, judged %d more", got, len(w.given("gives"))-asked, len(w.given("judge"))-judged)
	}
}

// The daemon dies between a patch and the check of what requires the unit.
func TestTheDaemonDiesBeforeWhatRequiresAPatchedUnit(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Gives: map[string]string{"shelf.model": "yes"}, Patch: patched("shelf.model"),
		Reviews: reviews(found(breaks("shelf.model", "")), found())})
	_, repo := w.desk()
	w.wrapHost()
	w.write("hold-at", `"task":"gives"`)
	term := w.begin(repo)
	w.arm()
	approve(term)
	w.held()
	w.killDaemon()
	finished(t, term, "Built: shelf.model")
	says(t, term, "shelf.search requires shelf.model, which changed: its evals pass", "Review: no blocking finding.")
	if got := w.result(repo).Review; !got.Ready {
		t.Errorf("%+v", got)
	}
	if out := w.run(repo, w.lgs, "build"); !strings.Contains(out, "their branch was reviewed") {
		t.Error(out)
	}
}

// A judge that is lost beside a command that fails: the builder is told of the
// command, and the judge's evals are not known, not failed.
func TestALostJudgeBesideAFailedCommand(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Gives: map[string]string{"shelf.model": "yes"},
		Patch:   map[string]map[string]string{"shelf.model": {"shelf.model.txt": "shelf.model patched\n", "fail": "x\n"}},
		Reviews: reviews(found(breaks("shelf.model", "")), found())})
	_, repo := w.shelf(part{name: "model"}, part{name: "search", requires: "model", command: "test ! -f fail"})
	w.wrapHost()
	w.atHost(`case $prompt in *'"task":"gives"'*) echo >"$root/lost" ;;
*'"task":"judge","unit":"shelf.search"'*) if [ -f "$root/lost" ]; then exit 1; fi ;; esac`)
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	// Prompts are kept in no order: all of the builder's are read.
	var told string
	for _, p := range w.given("patch") {
		if strings.Contains(p, `"unit":"shelf.search"`) {
			told += p
		}
	}
	if !strings.Contains(told, "test ! -f fail") {
		t.Fatal("the builder was not told of the command", told)
	}
	if strings.Contains(told, "the judge gave no verdict") {
		t.Error("a lost turn is a failure:", told)
	}
}
