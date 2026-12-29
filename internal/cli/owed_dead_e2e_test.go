//go:build darwin || linux

package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakehost"
)

// cancelPatch ends the run that patches shelf.model alone, from outside.
const cancelPatch = `import json,subprocess,sys
root,lgs=sys.argv[1:]
db=root+"/.legatus/centurion/data/centurion.db"
runs=json.loads(subprocess.run([lgs,"centurion","--database",db,"--json","run","list","--all"],capture_output=True,text=True,cwd=root).stdout)
for r in runs:
    i=r.get("input") or {}
    if r["status"] not in ("completed","failed","cancelled") and i.get("fix") and [u["unit"] for u in i["units"]]==["shelf.model"]:
        subprocess.run([lgs,"centurion","--database",db,"run","cancel",r["id"]],cwd=root)
`

// The run of model's patch is ended after its commit, while what it changed is
// asked. clock is patched beside it, so money is left for a second round, whose
// patch of model changed nothing that model gives. The first patch stays owed,
// and the next build asks about it, not about the second.
func TestADeadRunsPatchIsNotHiddenByTheNext(t *testing.T) {
	second := breaks("shelf.model", "")
	second["title"] = "Second"
	w := newInstall(t, fakehost.Replies{Gives: map[string]string{"shelf.model": "no"}, Patch: patched("shelf.model", "shelf.clock"),
		Reviews: reviews(found(breaks("shelf.model", ""), breaks("shelf.clock", "")), found(second), found())})
	_, repo := w.shelf(part{name: "model"}, part{name: "search", requires: "model"}, part{name: "clock"})
	w.wrapHost()
	w.write("cancel.py", cancelPatch)
	w.atHost(`case $prompt in *'"task":"gives"'*) if [ ! -f "$root/died" ]; then echo x >"$root/died"; env -i HOME="$root" PATH=/usr/bin:/bin python3 "$root/cancel.py" "$root" "` + w.lgs + `" >/dev/null 2>&1; sleep 3; fi ;;
*'"task":"patch"'*) if [ -f "$root/died" ]; then sed -i.bak 's/model patched/model again/' "$root/replies.json"; fi ;; esac`)
	term := w.begin(repo)
	approve(term)
	term.Exit()
	says(t, term, "its run ended cancelled")
	if got := w.result(repo).Review; got.Ready || !strings.Contains(got.Why, "patched one") {
		t.Fatalf("%+v\n%s", got, term.Text())
	}
	term = w.begin(repo)
	approve(term)
	term.Exit()
	if got := w.result(repo).Review; !got.Ready {
		t.Errorf("%+v\n%s", got, term.Text())
	}
}

// The design drops the only unit of one repository, whose branch still holds
// it: a finding of the other is patched all the same.
func TestAFindingIsPatchedBesideADroppedRepository(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Wrong: map[string]string{"shelf.model": "no"}, Reviews: reviews(found(breaks("shelf.model", "")))})
	folder, repo := w.shelf(part{name: "model"}, part{name: "clock"})
	two := filepath.Join(w.root, "two")
	if err := os.Mkdir(two, 0o755); err != nil {
		t.Fatal(err)
	}
	w.run(two, "git", "init", "-q")
	w.run(two, "git", "commit", "-q", "--allow-empty", "-m", "start")
	w.forma(two, "project", "add", "--as", "two", "desk")
	w.profiled(folder, "two")
	place := func(places string) {
		w.write(strings.TrimPrefix(folder, w.root)+"/graph/placement.json", `{"forma":"placement","version":1,"places":[`+places+`]}`)
	}
	model := `{"node":"` + partID(0) + `","repository":"desk","path":"model","language":"go"}`
	place(model + `,{"node":"` + partID(1) + `","repository":"two","path":"clock","language":"go"}`)
	w.commitDesign(folder)
	w.wrapHost()
	build := func() string {
		term := w.begin(repo)
		approve(term)
		term.Exit()
		return term.Text()
	}
	build()
	if err := os.RemoveAll(filepath.Join(folder, "graph", partID(1))); err != nil {
		t.Fatal(err)
	}
	place(model)
	w.commitDesign(folder)
	build()
	w.replies(fakehost.Replies{Patch: patched("shelf.model"), Reviews: reviews(found())})
	// A commit made in the dropped unit's repository while the question waits
	// is seen: nothing is patched on a question about other commits.
	patches := len(w.given("patch"))
	term := w.begin(repo)
	tmp := filepath.Join(w.root, "person")
	w.run(two, "git", "worktree", "add", "-q", tmp, "forma/build-1")
	w.write("person/by-hand.txt", "x\n")
	w.run(tmp, "git", "add", "-A")
	w.run(tmp, "git", "commit", "-q", "-m", "by hand")
	w.run(two, "git", "worktree", "remove", "--force", tmp)
	approve(term)
	finished(t, term, "Nothing was built now")
	says(t, term, "the branch changed since its review")
	if got := w.result(repo).Review; got.Ready || len(w.given("patch")) != patches {
		t.Fatalf("%+v, %d patches\n%s", got, len(w.given("patch"))-patches, term.Text())
	}
	// What is there now is reviewed; the patch is declined once more.
	w.replies(fakehost.Replies{Wrong: map[string]string{"shelf.model": "no"}, Reviews: reviews(found(breaks("shelf.model", "")))})
	build()
	// With nothing moved since, the recorded finding is patched.
	w.replies(fakehost.Replies{Patch: patched("shelf.model"), Reviews: reviews(found())})
	text := build()
	if got := w.result(repo).Review; !got.Ready || !strings.Contains(flat(text), "Patched shelf.model") {
		t.Errorf("%+v\n%s", got, text)
	}
}

// A finding nobody fixed, of a unit that is merged while what requires it is
// not: no reviewer can look at it, so none is asked. The result says what to do,
// and doing it works.
func TestAMergedFindingIsNotAskedOfAReviewer(t *testing.T) {
	declined := map[string]string{"shelf.model": "no"}
	w := newInstall(t, fakehost.Replies{Wrong: declined, Reviews: reviews(found(breaks("shelf.model", "")))})
	folder, repo := w.split()
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	term.Exit()
	w.run(repo, "git", "merge", "-q", "--no-ff", "-m", "merge", "forma/build-1")
	w.otherClock(folder)
	gone := [][]fakehost.Review{{{Gone: []string{"F1"}}}}
	w.replies(fakehost.Replies{Wrong: declined, Build: map[string]map[string]string{"shelf.clock": {"shelf.clock.txt": "new\n"}}, Reviews: gone})
	term = w.begin(repo)
	approve(term)
	term.Exit()
	if got := w.result(repo).Review; got.Ready {
		t.Fatalf("%+v\n%s", got, term.Text())
	}
	says(t, term, "no reviewer can be asked")
	named := regexp.MustCompile(`make a branch (forma/build-[0-9]+) of desk`).FindStringSubmatch(flat(term.Text()))
	if named == nil {
		t.Fatal("no branch is named:\n" + term.Text())
	}
	// As it says: mended, on a new branch of that name from what is checked out.
	tmp := filepath.Join(w.root, "person")
	w.run(repo, "git", "worktree", "add", "-q", "-b", named[1], tmp)
	w.write("person/shelf.model.txt", "mended\n")
	w.run(tmp, "git", "commit", "-q", "-am", "mended by hand")
	w.run(repo, "git", "worktree", "remove", "--force", tmp)
	w.replies(fakehost.Replies{Wrong: declined, Reviews: gone})
	term = w.begin(repo)
	approve(term)
	term.Exit()
	if got := w.result(repo).Review; !got.Ready {
		t.Errorf("%+v\n%s", got, term.Text())
	}
}
