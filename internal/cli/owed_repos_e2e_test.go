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
)

// split is a design with model in desk, and search, which requires it, and
// clock in two.
func (w *world) split() (folder, repo string) {
	w.t.Helper()
	folder, repo = w.shelf(part{name: "model"}, part{name: "search", requires: "model"}, part{name: "clock"})
	two := filepath.Join(w.root, "two")
	if err := os.Mkdir(two, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.run(two, "git", "init", "-q")
	w.run(two, "git", "commit", "-q", "--allow-empty", "-m", "start")
	w.forma(two, "project", "add", "--as", "two", "desk")
	w.profiled(folder, "two")
	var places []map[string]string
	for at, r := range []string{"desk", "two", "two"} {
		places = append(places, map[string]string{"node": partID(at), "repository": r,
			"path": []string{"model", "search", "clock"}[at], "language": "go"})
	}
	data, err := json.Marshal(map[string]any{"forma": "placement", "version": 1, "places": places})
	if err != nil {
		w.t.Fatal(err)
	}
	w.write(strings.TrimPrefix(folder, w.root)+"/graph/placement.json", string(data))
	w.commitDesign(folder)
	return folder, repo
}

// otherClock changes the design of clock, so that the next build builds it.
func (w *world) otherClock(folder string) {
	w.t.Helper()
	w.node(folder, partID(2), "library", "clock", deskSystem, map[string]any{"intent": "It is another clock.",
		"pattern": map[string]any{"name": "plain", "version": "1"}, "exposes": []any{map[string]any{"names": []string{"clock"}}},
		"invariants": []string{"`test -f shelf.clock.txt` succeeds"}})
	w.commitDesign(folder)
	w.replies(fakehost.Replies{Build: map[string]map[string]string{"shelf.clock": {"shelf.clock.txt": "new\n"}}, Reviews: reviews(found()),
		Gives: map[string]string{"shelf.model": "yes"}})
}

// onBuildBranch changes a build's branch as a person does, in a worktree.
func (w *world) onBuildBranch(repo, branch string, do func(tmp string)) {
	w.t.Helper()
	tmp := filepath.Join(w.root, "person")
	w.run(repo, "git", "worktree", "add", "-q", tmp, branch)
	do(tmp)
	w.run(repo, "git", "worktree", "remove", "--force", tmp)
}

func (w *world) judgedOf(unit string) (n int) {
	for _, p := range w.given("judge") {
		if strings.Contains(p, `"unit":"`+unit+`"`) {
			n++
		}
	}
	return n
}

// With one of two repositories merged, what the other holds is still reviewed.
func TestAReviewWithOneRepositoryMerged(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Reviews: [][]fakehost.Review{{{Fails: fakehost.FailsShape}}, {{}}}})
	repo, _ := w.twoRepositories()
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	w.run(repo, "git", "merge", "-q", "--no-ff", "-m", "merge", "forma/build-1")
	turns := len(w.given("review"))
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Nothing was built now")
	if got := w.result(repo).Review; !got.Reviewed || len(w.given("review")) == turns {
		t.Errorf("%+v\n%s", got, term.Text())
	}
}

// The patch that the latest review read is amended: what it found is still asked
// of, not the review before it.
func TestTheLatestReviewCountsAfterARewrite(t *testing.T) {
	// Its second patch writes what is there, so it is none: the finding stays. One
	// about the design would be asked in Forma, and no build starts then.
	latest := breaks("shelf.model", "")
	latest["title"] = "Another line is wrong"
	w := newInstall(t, fakehost.Replies{Patch: patched("shelf.model"),
		Reviews: reviews(found(breaks("shelf.model", "")), found(latest), found())})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "Another line is wrong", "not ready to merge: 1 blocking finding")
	w.onBuildBranch(repo, "forma/build-1", func(tmp string) {
		w.write("person/shelf.model.txt", "amended\n")
		w.run(tmp, "git", "commit", "-q", "-a", "--amend", "--no-edit")
	})
	w.replies(fakehost.Replies{Wrong: map[string]string{"shelf.model": "The line holds."}, Reviews: reviews(found())})
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Nothing was built now")
	says(t, term, "Another line is wrong", "not ready to merge")
	if got := w.result(repo).Review; got.Ready {
		t.Errorf("%+v", got)
	}
}

// Two findings of one title: saying one is gone keeps the other.
func TestOneGoneOfTwoFindingsWithOneTitle(t *testing.T) {
	same := func(unit string) map[string]any {
		f := breaks(unit, "")
		f["title"], f["detail"] = "An error is dropped", "It is dropped in "+unit
		return f
	}
	// Neither is patched.
	wrong := map[string]string{"shelf.model": "The line holds.", "shelf.clock": "The line holds."}
	w := newInstall(t, fakehost.Replies{Wrong: wrong, Reviews: reviews(found(same("shelf.model"), same("shelf.clock")))})
	_, repo := w.shelf(part{name: "model"}, part{name: "clock"})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: ")
	w.onBuildBranch(repo, "forma/build-1", func(tmp string) {
		w.write("person/shelf.model.txt", "mended\n")
		w.run(tmp, "git", "commit", "-q", "-am", "mended")
	})
	// The reviewer names model's by what the task calls it: its ID, else its title.
	gone := "An error is dropped"
	w.replies(fakehost.Replies{Wrong: wrong, Reviews: [][]fakehost.Review{{{Gone: []string{"F1", gone}}}}})
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Nothing was built now")
	says(t, term, "not ready to merge: 1 blocking finding")
	if got := w.result(repo).Review; got.Ready {
		t.Errorf("%+v", got)
	}
	var asked bool
	for _, p := range w.given("review") {
		asked = asked || regexp.MustCompile(`"id":"F1","units":\["shelf.model"\]`).MatchString(p)
	}
	if !asked {
		t.Error("the reviewer was not asked by ID")
	}
}

// The run of a patch is ended after its commit, before it says what the patch
// changed: the patch stays owed, and the next build asks about it.
func TestAPatchWhoseRunDiedStaysOwed(t *testing.T) {
	second := breaks("shelf.model", "")
	second["title"] = "Second"
	w := newInstall(t, fakehost.Replies{Gives: map[string]string{"shelf.model": "no"}, Patch: patched("shelf.model"),
		Reviews: reviews(found(breaks("shelf.model", "")), found(second), found())})
	_, repo := w.shelf(part{name: "model"}, part{name: "search", requires: "model"})
	w.wrapHost()
	w.write("cancel.py", `import json,subprocess,sys
root,lgs=sys.argv[1:]
db=root+"/.legatus/centurion/data/centurion.db"
runs=json.loads(subprocess.run([lgs,"centurion","--database",db,"--json","run","list","--all"],capture_output=True,text=True,cwd=root).stdout)
for r in runs:
    if r["status"] not in ("completed","failed","cancelled") and r["id"]!=r["root_run_id"]:
        subprocess.run([lgs,"centurion","--database",db,"run","cancel",r["id"]],cwd=root)
`)
	w.atHost(`case $prompt in *'"task":"gives"'*) if [ ! -f "$root/died" ]; then echo x >"$root/died"; env -i HOME="$root" PATH=/usr/bin:/bin /usr/bin/python3 "$root/cancel.py" "$root" "` + w.lgs + `" >>"$root/cancel.log" 2>&1; sleep 3; fi ;;
esac`)
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "its run ended cancelled")
	if got := w.result(repo).Review; got.Ready {
		t.Errorf("%+v\n%s", got, term.Text())
	}
	asked := len(w.given("gives"))
	term = w.begin(repo)
	says(t, term, "was not followed up")
	approve(term)
	finished(t, term, "Nothing was built now")
	// The patch is settled; the second finding, which no round came to patch,
	// is what is left.
	if got := w.result(repo).Review; strings.Contains(got.Why, "patched one") || len(w.given("gives")) == asked {
		t.Errorf("%+v\n%s", got, term.Text())
	}
}

// A patch merged in one repository leaves what requires it, unmerged in the
// other, to be checked.
func TestADependentIsCheckedAcrossAMerge(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Gives: map[string]string{"shelf.model": "yes"}, Patch: patched("shelf.model"),
		Reviews: reviews(found(breaks("shelf.model", "")), found())})
	folder, repo := w.split()
	w.wrapHost()
	w.atHost(`case $prompt in *'"task":"gives"'*) echo >"$root/lost" ;;
*'"task":"judge","unit":"shelf.search"'*) if [ -f "$root/lost" ]; then exit 1; fi ;; esac`)
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Build is done")
	says(t, term, "not ready to merge")
	os.Remove(filepath.Join(w.root, "lost"))
	w.run(repo, "git", "merge", "-q", "--no-ff", "-m", "merge", "forma/build-1")
	w.otherClock(folder)
	judged := w.judgedOf("shelf.search")
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.clock")
	if got := w.result(repo).Review; !got.Ready || w.judgedOf("shelf.search") == judged {
		t.Errorf("%+v, search judged %d times\n%s", got, w.judgedOf("shelf.search")-judged, term.Text())
	}
}

// A finding patched and then merged is patched: it blocks nothing, and what
// requires the unit in the other repository is checked.
func TestAPatchMergedCountsAsPatched(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Gives: map[string]string{"shelf.model": "yes"}, Patch: patched("shelf.model"),
		Reviews: reviews(found(breaks("shelf.model", "")), found())})
	folder, repo := w.split()
	w.wrapHost()
	w.write("hold-at", `"task":"gives"`)
	term := w.begin(repo)
	w.arm()
	approve(term)
	w.held()
	w.run(repo, w.lgs, "build", "--stop")
	term.Exit()
	w.run(repo, "git", "merge", "-q", "--no-ff", "-m", "merge", "forma/build-1")
	w.otherClock(folder)
	judged := w.judgedOf("shelf.search")
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.clock")
	if got := w.result(repo).Review; !got.Ready || w.judgedOf("shelf.search") == judged {
		t.Errorf("%+v\n%s", got, term.Text())
	}
}

// A finding of a merged unit that was not patched is still owed while what
// requires the unit is not merged, and a round of fixing patches it on a new
// branch.
func TestAMergedUnitsFindingIsPatched(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Wrong: map[string]string{"shelf.model": "no"},
		Reviews: reviews(found(breaks("shelf.model", "")), found())})
	folder, repo := w.split()
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Build is done")
	says(t, term, "not ready to merge")
	w.run(repo, "git", "merge", "-q", "--no-ff", "-m", "merge", "forma/build-1")
	w.otherClock(folder)
	w.replies(fakehost.Replies{Build: map[string]map[string]string{"shelf.clock": {"shelf.clock.txt": "new\n"}},
		Patch: patched("shelf.model"), Reviews: reviews(found(), found())})
	term = w.begin(repo)
	approve(term)
	finished(t, term, "Built: shelf.clock")
	says(t, term, "Patched shelf.model")
	if got := w.result(repo).Review; !got.Ready {
		t.Errorf("%+v\n%s", got, term.Text())
	}
}
