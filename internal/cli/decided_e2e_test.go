//go:build darwin || linux

package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/faketerm"
)

// notReady fails when the last run called the branch ready.
func notReady(t *testing.T, w *world, repo string) {
	t.Helper()
	if got := w.result(repo); got.Review.Ready {
		t.Errorf("called ready: %+v", got)
	}
}

// tries runs lgs build, which is to end with no question: one that asks is told
// no.
func (w *world) tries(repo string, args ...string) (text string, ok bool) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := w.lgsIn(repo, append([]string{"build"}, args...)...)
	timed := exec.CommandContext(ctx, cmd.Path, cmd.Args[1:]...)
	timed.Dir, timed.Env = cmd.Dir, cmd.Env
	out, err := timed.CombinedOutput()
	if ctx.Err() != nil {
		w.run(repo, w.lgs, "build", "--stop")
		w.t.Error("it asks, or does not end:", flat(string(out)))
	}
	return flat(string(out)), err == nil
}

// Leaving the design as it is leaves its lines binding: code that breaks one is
// patched, also when the reviewer says that the finding repeats the decision.
func TestADecisionDoesNotExcuseCode(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model")))})
	folder, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	w.build(t, repo, "Waiting for you: 1 decision in Forma")
	q := w.open(folder, "question")
	w.answers(folder, q, leave)
	// The second also has the words of what was turned down.
	same := silent("The model is silent", "shelf.model")
	same["quote"] = "`test -f shelf.model.txt` succeeds"
	w.replies(fakehost.Replies{Patch: patched("shelf.model"),
		Reviews: reviews(found(), found(repeating(breaks("shelf.model", ""), q.Name), same), found())})
	w.addPart(folder, 1, "clock")
	text := w.build(t, repo, "Built: shelf.clock")
	holds(t, text, "Patched shelf.model", `"Wrong in shelf.model"`, `"The model is silent"`, "Review: no blocking finding.")
	if n := len(w.given("patch")); n != 1 {
		t.Error(n, "patches")
	}
}

// A decision holds while the specs of its units are what they were when it was
// made: a change that was accepted before it does not count.
func TestADecisionCountsFromWhenItWasMade(t *testing.T) {
	r := fakehost.Replies{Reviews: reviews(found(between("Specs differ", "shelf.clock", "shelf.model"), silent("The model is silent", "shelf.model"))),
		Second: map[string][]fakehost.Second{"Specs differ": {{Is: "conflict", Question: "Does it tell the day?", Undo: "cheap",
			Edits: []fakehost.Edit{{Node: "shelf.model", Manifest: map[string]any{"intent": "It is a model with the day."}}}}}}}
	w := newInstall(t, r)
	folder, repo := w.shelf(part{name: "model"}, part{name: "clock"})
	w.wrapHost()
	w.build(t, repo, "Waiting for you: 2 decisions in Forma")
	p, q := w.open(folder, "proposal"), w.open(folder, "question")
	w.forma(folder, "record", folder, p.Name, "accepted")
	w.forma(folder, "spec", folder)
	w.commitDesign(folder)
	w.answers(folder, q, leave)
	// In other words, and in the same.
	w.replies(fakehost.Replies{Reviews: reviews(found(repeating(silent("Nothing says what a model is", "shelf.model"), q.Name),
		silent("The model is silent", "shelf.model")))})
	text := w.build(t, repo, "Built: shelf.model")
	holds(t, text, "Review: no blocking finding.", "Turned down before", "Nothing says what a model is", q.Name)
	if got := w.result(repo); !got.Review.Ready || len(w.records(folder)) != 2 {
		t.Errorf("%+v %+v", got, w.records(folder))
	}
}

// edited writes keys of a node by hand, as a person does, and commits it.
func (w *world) edited(folder, id string, set map[string]any) {
	w.t.Helper()
	file := filepath.Join(folder, "graph", id, "node.json")
	data, err := os.ReadFile(file)
	if err != nil {
		w.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		w.t.Fatal(err)
	}
	for k, v := range set {
		m[k] = v
	}
	if data, err = json.MarshalIndent(m, "", "  "); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o644); err != nil {
		w.t.Fatal(err)
	}
	w.commitDesign(folder)
}

// cites writes the decision by hand that follows a question's answer.
func (w *world) cites(folder string, q asks, unit string) {
	w.t.Helper()
	products, _ := filepath.Glob(filepath.Join(folder, "graph", "PROD-*"))
	w.node(folder, "ADR-00000000-0000-7000-8000-0000000000a1", "decision", "by-hand", filepath.Base(products[0]),
		map[string]any{"status": "accepted", "about": []string{unit}, "cites": []any{map[string]any{"ref": q.ID}}})
	w.commitDesign(folder)
}

// A question that was answered without an option is not turned down. Nothing is
// decided until the person says it by hand, and they are told how.
func TestAnAnswerWithNoOption(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"a decision cites it", "the option is written"} {
		t.Run(how, func(t *testing.T) {
			w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model")))})
			folder, repo := w.shelf(part{name: "model"})
			w.wrapHost()
			w.build(t, repo, "Waiting for you: 1 decision in Forma")
			q := w.open(folder, "question")
			w.forma(folder, "record", folder, q.Name, "answered")
			w.commitDesign(folder)
			out, _ := w.tries(repo)
			holds(t, out, "nothing to build", "not ready to merge", q.Name+" was answered without an option",
				`"answer": "<option>"`, filepath.Join(folder, "graph", q.ID, "node.json"), "cites")
			if strings.Contains(out, "Turned down") {
				t.Error(out)
			}
			// Another part is built; the question stays what it is.
			w.addPart(folder, 1, "clock")
			text := w.build(t, repo, "Built: shelf.clock")
			holds(t, text, "Waiting for you: 1 decision in Forma", "not ready to merge", "was answered without an option")
			notReady(t, w, repo)
			if n := len(w.records(folder)); n != 1 {
				t.Error(n, "records")
			}

			w.replies(fakehost.Replies{Reviews: reviews(found())})
			if how == "the option is written" {
				w.edited(folder, q.ID, map[string]any{"answer": leave})
				holds(t, w.build(t, repo, "The recorded review stands."), "Review: no blocking finding.", "Turned down before")
			} else {
				w.cites(folder, q, partID(0))
				holds(t, w.build(t, repo, "Built: shelf.model"), "Review: no blocking finding.")
			}
			if got := w.result(repo); !got.Review.Ready || got.State != "done" {
				t.Errorf("%+v", got)
			}
		})
	}
}

// large is a project whose question is about a node that no model turn holds.
func large(t *testing.T, drafts ...fakehost.CatchUp) (w *world, folder, repo string, q asks) {
	t.Helper()
	w = newInstall(t, fakehost.Replies{Reviews: reviews(found(between("They differ", "shelf.clock", "shelf.model")), found()), Answers: drafts})
	folder, repo = w.shelf(part{name: "clock"})
	w.wrapHost()
	w.node(folder, partID(1), "library", "model", deskSystem, map[string]any{"intent": strings.Repeat("It is a model. ", 1500),
		"pattern": map[string]any{"name": "plain", "version": "1"}, "exposes": []any{map[string]any{"names": []string{"model"}}},
		"invariants": []string{"`test -f shelf.model.txt` succeeds"}})
	w.commitDesign(folder)
	w.build(t, repo, "Waiting for you: 1 decision in Forma")
	q = w.open(folder, "question")
	w.answers(folder, q, sayIt)
	return w, folder, repo, q
}

// An answer about a node that is too large for a model is followed: the model is
// given the others, the decision is made, and the person is told what was left
// out.
func TestAnAnswerAboutALargeNode(t *testing.T) {
	w, folder, repo, q := large(t, fakehost.CatchUp{Why: "It was answered.", Edits: []fakehost.Edit{{Node: "shelf.clock",
		Manifest: map[string]any{"intent": "It is a clock, and says so."}}}})
	term := w.begin(repo)
	says(t, term, "Decided: "+sayIt, "It is a clock, and says so.", "Too large for a model", "shelf.model")
	drafts := strings.Join(w.given("answers"), "\n")
	if !strings.Contains(drafts, `"nodes_left_out":["shelf.model"]`) || strings.Contains(drafts, "It is a model. It is a model.") {
		t.Error("the model was not told of what was left out, or was given it")
	}
	approve(term)
	term.Wait("Approve to start.")
	approve(term)
	finished(t, term, "Built: ")
	says(t, term, "Review: no blocking finding.")
	if got := w.inSpecs(folder, "Decided: "+sayIt); !strings.Contains(got, "clock") || !strings.Contains(got, "model") {
		t.Error("the decision is in", got)
	}
	if n := strings.Count(w.commits(repo), "shelf."); n != 4 || len(w.records(folder)) != 2 {
		t.Error(w.commits(repo), w.records(folder), q.Name)
	}
}

// An answer that no draft satisfies, or that the person regrets, never leaves a
// project that cannot be built: the message names two ways out by hand.
func TestTheWaysOutOfAnAnswerByHand(t *testing.T) {
	t.Parallel()
	bad := fakehost.CatchUp{Why: "It was answered.", Edits: []fakehost.Edit{{Node: "shelf.model", Manifest: map[string]any{"intent": ""}}}}
	for _, how := range []string{"a decision cites it", "the person turns it down after all"} {
		t.Run(how, func(t *testing.T) {
			w, folder, repo, q := answered(t, bad)
			out, _ := w.tries(repo)
			holds(t, out, "Nothing was built", "To settle it by hand", "cites", q.ID,
				`"answer": "`+leave+`"`, filepath.Join(folder, "graph", q.ID, "node.json"))
			drafts := len(w.given("answers"))
			if how == "a decision cites it" {
				w.cites(folder, q, partID(0))
				holds(t, w.build(t, repo, "Built: shelf.model"), "Review: no blocking finding.")
			} else {
				w.edited(folder, q.ID, map[string]any{"answer": leave})
				holds(t, w.build(t, repo, "The recorded review stands."), "Review: no blocking finding.", "Turned down before")
			}
			if got := w.result(repo); !got.Review.Ready || len(w.given("answers")) != drafts {
				t.Errorf("%+v, %d drafts", got, len(w.given("answers"))-drafts)
			}
		})
	}
}

// cutAtCommit has forma killed as it is about to commit the change that the
// run was approved to make, its step and the daemon with it, so that nothing
// has put the change back yet.
func (w *world) cutAtCommit(t *testing.T, term *faketerm.Terminal) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	// The step is the parent of forma, which is the parent of its git.
	w.write("cut/git", "#!/bin/sh\ncase \" $* \" in *' commit '*) ps -o ppid= -p $PPID | tr -d ' ' >'"+w.root+"/applying'; "+
		"while [ -e '"+w.root+"/held' ]; do sleep 0.1; done; kill -9 $PPID; exit 1 ;; esac\nexec '"+git+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(w.root, "cut", "git"), 0o700); err != nil {
		t.Fatal(err)
	}
	w.write("held", "")
	w.write("cutting", "")
	w.write("hook-forma", "if [ \"$1 $2\" = 'change apply' ] && rm '"+w.root+"/cutting' 2>/dev/null; then PATH='"+w.root+"/cut':$PATH; export PATH; fi\n")
	approve(term)
	pid := w.applying(term)
	// The screen is left first: it would start the daemon again.
	term.Send("q")
	term.Exit()
	w.killDaemon()
	w.killStep(pid)
	if err := os.Remove(filepath.Join(w.root, "held")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
}

// Forma is killed in the middle of a change. With nothing of the person's in
// the way it is put back, and they are told. With a spec that they have edited
// since, it is not: they are shown forma's words, and no advice to write the
// specs, which would write over their edit.
func TestAChangeThatIsCutShortInTheMiddle(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]bool{"put back": false, "a spec is edited": true} {
		t.Run(name, func(t *testing.T) {
			w, folder, repo, q := answered(t, saysSo())
			term := w.begin(repo)
			says(t, term, "Decided: "+sayIt)
			head := w.head(folder)
			w.cutAtCommit(t, term)
			if w.head(folder) != head || w.run(folder, "git", "status", "--porcelain") == "" {
				t.Fatal("the change is not half made")
			}
			if !edit {
				holds(t, flat(w.run(repo, w.lgs, "build", "--stop")), "was cut short: it is as it was before the change")
				term = w.begin(repo)
				approve(term)
				w.waitLong(term, "Approve to start.")
				approve(term)
				finished(t, term, "Built: shelf.model")
				w.followed(t, folder, repo, q)
				return
			}
			spec := filepath.Join(folder, "generated", "specs", "shelf.model.md")
			was, err := os.ReadFile(spec)
			if err != nil {
				t.Fatal(err)
			}
			mine := string(was) + "\nMY EDIT\n"
			if err := os.WriteFile(spec, []byte(mine), 0o644); err != nil {
				t.Fatal(err)
			}
			w.run(repo, w.lgs, "build", "--stop")
			out, ok := w.tries(repo)
			if ok {
				t.Error("built:", out)
			}
			holds(t, out, "cut short", "is not put back", "generated/specs/shelf.model.md", "then delete")
			if strings.Contains(out, "forma spec") {
				t.Error("advised to write over the edit:", out)
			}
			if now, _ := os.ReadFile(spec); string(now) != mine || w.head(folder) != head {
				t.Error("the person's edit was lost or committed:", w.run(folder, "git", "log", "--stat", "--format=%h %s", "-2"))
			}
			// The way out that forma says.
			w.run(folder, "git", "checkout", "-q", "HEAD", "--", "generated", "graph")
			w.run(folder, "git", "clean", "-q", "-fd", "--", "generated", "graph")
			term = w.begin(repo)
			approve(term)
			w.waitLong(term, "Approve to start.")
			approve(term)
			finished(t, term, "Built: shelf.model")
			w.followed(t, folder, repo, q)
		})
	}
}

// Forma is committing the change when the build is stopped: every command of
// forma's waits for it, and the stop names the commit.
func TestAStopWhileFormaCommits(t *testing.T) {
	w, folder, repo, _ := answered(t, saysSo())
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	// forma is held inside its commit, with the change half made.
	w.write("held/git", "#!/bin/sh\ncase \" $* \" in *' commit '*) echo $PPID >'"+w.root+"/applying'; "+
		"while [ -e '"+w.root+"/hold' ]; do sleep 0.1; done ;; esac\nexec '"+git+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(w.root, "held", "git"), 0o700); err != nil {
		t.Fatal(err)
	}
	w.write("hold", "")
	w.write("holding", "")
	term := w.begin(repo)
	says(t, term, "Decided: "+sayIt)
	// Only now: the start of a build asks for the help of this command.
	w.write("hook-forma", "if [ \"$1 $2\" = 'change apply' ] && rm '"+w.root+"/holding' 2>/dev/null; then PATH='"+w.root+"/held':$PATH; export PATH; fi\n")
	head := w.head(folder)
	approve(term)
	w.applying(term)
	term.Send("q")
	term.Exit()
	released := make(chan error, 1)
	go func() {
		time.Sleep(5 * time.Second)
		released <- os.Remove(filepath.Join(w.root, "hold"))
	}()
	out := flat(w.run(repo, w.lgs, "build", "--stop"))
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	made := strings.TrimSpace(w.run(folder, "git", "log", "--format=%h", head+"..HEAD"))
	if made == "" {
		t.Fatal("no change was made")
	}
	holds(t, out, "is made and stays: commit "+made+" in "+folder)
}

// A spec that the person edited before the build is stale: they are not told to
// write the specs, which would write over the edit, until it is committed.
func TestAnEditedSpecIsNotAdvisedOver(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	folder, repo := w.shelf(part{name: "model"})
	spec := filepath.Join(folder, "generated", "specs", "shelf.model.md")
	was, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec, append(was, "MY EDIT\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	out, ok := w.tries(repo)
	holds(t, out, "spec stale: generated/specs/shelf.model.md", "holds changes that are not committed: commit them or put them back")
	if ok || strings.Contains(out, "forma spec") {
		t.Error("advised to write over the edit:", out)
	}
	w.run(folder, "git", "commit", "-q", "-a", "-m", "mine")
	out, _ = w.tries(repo)
	holds(t, out, "(forma spec", "Run a command of forma named above as 'lgs forma <command> "+folder+"'.")
}

// A spec that the person changes once the run is under way is found before a
// model drafts anything.
func TestASpecEditedBeforeTheDraft(t *testing.T) {
	w, folder, repo, _ := answered(t, saysSo())
	spec := filepath.Join(folder, "generated", "specs", "shelf.model.md")
	// The first read of the design in a copy is the run's, for the draft.
	w.write("hook-forma", "if [ \"$1 $2\" = 'change read' ] && rm '"+w.root+"/edit' 2>/dev/null; then echo 'MY EDIT' >>'"+spec+"'; fi\n")
	w.write("edit", "")
	head := w.head(folder)
	term := faketerm.Start(t, w.lgsIn(repo, "build"))
	finished(t, term, "Nothing was built")
	says(t, term, "generated/specs/shelf.model.md", "not committed", "No model was called")
	if now, _ := os.ReadFile(spec); !strings.HasSuffix(string(now), "MY EDIT\n") || w.head(folder) != head {
		t.Error("lost, or something was committed:", w.run(folder, "git", "log", "--format=%s", "-3"))
	}
}

// A spec that the person edits while the question of a change is on the screen:
// nothing is changed, and they are told.
func TestASpecEditedAtTheQuestionOfAChange(t *testing.T) {
	w, folder, repo, _ := answered(t, saysSo())
	term := w.begin(repo)
	says(t, term, "Decided: "+sayIt)
	head := w.head(folder)
	spec := filepath.Join(folder, "generated", "specs", "shelf.model.md")
	if err := os.WriteFile(spec, []byte("MY EDIT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	approve(term)
	finished(t, term, "Nothing was built")
	says(t, term, "generated/specs/shelf.model.md", "not committed")
	if now, _ := os.ReadFile(spec); string(now) != "MY EDIT\n" || w.head(folder) != head {
		t.Error("lost, or something was committed:", string(now), w.run(folder, "git", "log", "--format=%s", "-3"))
	}
	w.run(folder, "git", "checkout", "-q", "--", "generated")
	term = w.begin(repo)
	approve(term)
	term.Wait("Approve to start.")
	approve(term)
	finished(t, term, "Built: shelf.model")
}

// A unit that a design finding names is not patched, also not for its code: the
// finding stays owed, and is fixed once the person has decided.
func TestCodeUnderADesignFindingWaits(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Patch: patched("shelf.model", "shelf.clock"),
		Reviews: reviews(found(breaks("shelf.model", ""), silent("The model is silent", "shelf.model"), breaks("shelf.clock", "")), found())})
	folder, repo := w.shelf(part{name: "model"}, part{name: "clock"}, part{name: "search", requires: "clock"})
	w.wrapHost()
	text := w.build(t, repo, "Waiting for you: 1 decision in Forma")
	holds(t, text, "Patched shelf.clock", "not ready to merge: 2 blocking findings", "It is patched once you have decided")
	if got := w.commits(repo); strings.Count(got, "shelf.model") != 1 || strings.Count(got, "shelf.clock") != 2 {
		t.Error(got)
	}
	w.answers(folder, w.open(folder, "question"), leave)
	reviewed := len(w.given("review"))
	term := w.begin(repo)
	says(t, term, "To be patched:", "Wrong in shelf.model")
	approve(term)
	finished(t, term, "Fixed and reviewed.")
	says(t, term, "Patched shelf.model", "Review: no blocking finding.")
	if got := w.result(repo); !got.Review.Ready || len(w.given("review")) != reviewed+1 {
		t.Errorf("%+v, %d reviews", got, len(w.given("review"))-reviewed)
	}
}

// A design finding that names no unit holds back nobody.
func TestADesignFindingOfNoUnitHoldsBackNobody(t *testing.T) {
	f := silent("Nobody says", "shelf.model")
	f["units"] = []string{}
	w := newInstall(t, fakehost.Replies{Patch: patched("shelf.model"), Reviews: reviews(found(breaks("shelf.model", ""), f), found())})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	holds(t, w.build(t, repo, "Waiting for you: 1 decision in Forma"), "Patched shelf.model", "not ready to merge: 1 blocking finding")
}

// A review that found more than is kept is made again before the branch is
// called ready.
func TestAReviewThatWasCutIsMadeAgain(t *testing.T) {
	var many []map[string]any
	for i := range 41 {
		many = append(many, silent("Silent about "+strings.Repeat("x", i+1), "shelf.model"))
	}
	w := newInstall(t, fakehost.Replies{Reviews: reviews(found(many...))})
	folder, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	turnDown := func() (n int) {
		for _, q := range w.records(folder) {
			if q.Status == "open" {
				n++
				w.forma(folder, "record", "--answer", leave, folder, q.Name, "answered")
			}
		}
		w.commitDesign(folder)
		return n
	}
	w.build(t, repo, "Waiting for you: 40 decisions in Forma")
	if n := turnDown(); n != 40 {
		t.Fatal(n, "were asked")
	}
	term := w.begin(repo)
	says(t, term, "the last review found more than is kept")
	approve(term)
	finished(t, term, "Waiting for you: 1 decision in Forma")
	notReady(t, w, repo)
	if n := len(w.given("review")); n != 2 {
		t.Error(n, "reviews")
	}
	if n := turnDown(); n != 1 {
		t.Fatal(n, "were asked")
	}
	holds(t, w.build(t, repo, "The recorded review stands."), "Review: no blocking finding.")
	if got := w.result(repo); !got.Review.Ready || len(w.given("review")) != 2 {
		t.Errorf("%+v, %d reviews", got, len(w.given("review")))
	}
}

// Two findings in the same words with other evidence are one question, and what
// comes after them is asked too.
func TestTwoFindingsInTheSameWords(t *testing.T) {
	shown := silent("The model is silent", "shelf.model")
	shown["evidence"] = []any{map[string]any{"file": "shelf.model.txt", "what": "its line"}}
	w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model"), shown,
		silent("The model is dark", "shelf.model")))})
	folder, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	text := w.build(t, repo, "Waiting for you: 2 decisions in Forma")
	if strings.Contains(text, "Not all that the review leaves to you was asked") || len(w.records(folder)) != 2 {
		t.Error(text, w.records(folder))
	}
}

// A question that is answered while a run goes on: the run says what is next.
func TestAnAnswerDuringARun(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model"))), Answers: []fakehost.CatchUp{saysSo()}})
	folder, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	w.build(t, repo, "Waiting for you: 1 decision in Forma")
	q := w.open(folder, "question")
	w.addPart(folder, 1, "clock")
	w.write("hold-at", `"task":"review"`)
	term := w.begin(repo, "shelf.clock")
	w.arm()
	approve(term)
	w.held()
	w.answers(folder, q, sayIt)
	finished(t, term, "Built: shelf.clock")
	says(t, term, "not ready to merge", "was decided in Forma. Run lgs build again")
	notReady(t, w, repo)
}
