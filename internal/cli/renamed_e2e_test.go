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

// A rename of a unit, or of the system above it, forgets nothing that was asked
// about the unit: what is not decided keeps the branch from being ready, and
// what was decided is drafted.
func TestWhatWasAskedSurvivesARename(t *testing.T) {
	t.Parallel()
	renames := map[string]struct {
		now    string // the unit's name after it
		rename func(w *world, folder string)
	}{
		"the unit": {"shelf.tome", func(w *world, folder string) {
			w.edited(folder, partID(0), map[string]any{"name": "tome", "invariants": []string{"`test -f shelf.tome.txt` succeeds"}})
		}},
		"its system": {"rack.model", func(w *world, folder string) {
			w.edited(folder, partID(0), map[string]any{"invariants": []string{"`test -f rack.model.txt` succeeds"}})
			w.edited(folder, deskSystem, map[string]any{"name": "rack"})
		}},
	}
	for what, r := range renames {
		t.Run(what+", answered without an option", func(t *testing.T) {
			w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model")), found())})
			folder, repo := w.shelf(part{name: "model"})
			w.wrapHost()
			w.build(t, repo, "Waiting for you: 1 decision in Forma")
			q := w.open(folder, "question")
			w.forma(folder, "record", folder, q.Name, "answered")
			r.rename(w, folder)
			if what == "the unit" {
				// A build of another unit alone does not pass over it either.
				w.addPart(folder, 1, "clock")
				holds(t, w.build(t, repo, "Built: shelf.clock", "shelf.clock"), "Waiting for you: 1 decision in Forma", "not ready to merge", q.Name)
				notReady(t, w, repo)
			}
			text := w.build(t, repo, "Built: "+r.now)
			holds(t, text, "Waiting for you: 1 decision in Forma", "not ready to merge", q.Name)
			notReady(t, w, repo)
			w.edited(folder, q.ID, map[string]any{"answer": leave})
			w.build(t, repo, "The recorded review stands.")
			if got := w.result(repo); !got.Review.Ready {
				t.Errorf("%+v", got)
			}
		})
		t.Run(what+", answered so that the design changes", func(t *testing.T) {
			w, folder, repo, q := answered(t, fakehost.CatchUp{Why: "It was answered.", Edits: []fakehost.Edit{{Node: r.now,
				Manifest: map[string]any{"intent": "It is a model, and says so."}}}})
			r.rename(w, folder)
			term := w.begin(repo, r.now)
			approve(term)
			if !strings.Contains(flat(term.Text()), "Decided: "+sayIt) {
				finished(t, term, "Built: "+r.now)
				t.Fatalf("no draft of the change: %+v", w.result(repo).Review)
			}
			term.Wait("Approve to start.")
			approve(term)
			finished(t, term, "Built: "+r.now)
			if got := w.result(repo); !got.Review.Ready {
				t.Errorf("%+v", got)
			}
			if w.inSpecs(folder, "Decided: "+sayIt) == "" || w.inSpecs(folder, "It is a model, and says so.") == "" {
				t.Error("the answer was not followed for", q.Name)
			}
		})
	}
}

// A unit that was asked about and is deleted takes no decision with it: Forma has
// the person name another node in the question, and the branch is not ready until
// the question is settled.
func TestWhatWasAskedOfADeletedUnit(t *testing.T) {
	t.Parallel()
	remove := func(w *world, folder, id string) {
		if err := os.RemoveAll(filepath.Join(folder, "graph", partID(0))); err != nil {
			w.t.Fatal(err)
		}
		w.edited(folder, id, map[string]any{"about": []string{deskSystem}})
	}
	parts := []part{{name: "model"}, {name: "clock"}}
	t.Run("answered without an option", func(t *testing.T) {
		w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model")), found())})
		folder, repo := w.shelf(parts...)
		w.wrapHost()
		w.build(t, repo, "Waiting for you: 1 decision in Forma")
		q := w.open(folder, "question")
		w.forma(folder, "record", folder, q.Name, "answered")
		remove(w, folder, q.ID)
		w.addPart(folder, 2, "lamp")
		holds(t, w.build(t, repo, "Built: shelf.lamp"), "Waiting for you: 1 decision in Forma", "not ready to merge", q.Name)
		notReady(t, w, repo)
		w.edited(folder, q.ID, map[string]any{"answer": leave})
		w.build(t, repo, "The recorded review stands.")
		if got := w.result(repo); !got.Review.Ready {
			t.Errorf("%+v", got)
		}
	})
	t.Run("answered so that the design changes", func(t *testing.T) {
		w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model")), found()),
			Answers: []fakehost.CatchUp{{Why: "The unit is gone.", Edits: []fakehost.Edit{}}}})
		folder, repo := w.shelf(parts...)
		w.wrapHost()
		w.build(t, repo, "Waiting for you: 1 decision in Forma")
		q := w.open(folder, "question")
		w.answers(folder, q, sayIt)
		remove(w, folder, q.ID)
		// A build of one node is about none of the question's units.
		w.addPart(folder, 2, "lamp")
		holds(t, w.build(t, repo, "Built: shelf.lamp", "shelf.lamp"), "not ready to merge", q.Name)
		notReady(t, w, repo)
		term := w.begin(repo)
		says(t, term, "Decided: "+sayIt)
		approve(term)
		term.Wait("Approve to start.")
		approve(term)
		term.Exit()
		if got := w.result(repo); !got.Review.Ready {
			t.Errorf("%+v\n%s", got, flat(term.Text()))
		}
	})
	t.Run("answered without an option, then so that the design changes", func(t *testing.T) {
		w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model")), found()),
			Answers: []fakehost.CatchUp{{Why: "The unit is gone.", Edits: []fakehost.Edit{}}}})
		folder, repo := w.shelf(parts...)
		w.wrapHost()
		w.build(t, repo, "Waiting for you: 1 decision in Forma")
		q := w.open(folder, "question")
		w.forma(folder, "record", folder, q.Name, "answered")
		remove(w, folder, q.ID)
		w.addPart(folder, 2, "lamp")
		holds(t, w.build(t, repo, "Built: shelf.lamp"), "what was asked in Forma is not decided ("+q.Name)
		w.edited(folder, q.ID, map[string]any{"answer": sayIt})
		// A build of one node does not make the change, and says which one does:
		// the first time and when there is nothing left to say again.
		plain := "run lgs build without a node to draft the change of the design that follows from " + q.Name
		first := w.build(t, repo, "The recorded review stands.", "shelf.clock")
		again, _ := w.tries(repo, "shelf.clock")
		for _, text := range []string{first, again} {
			holds(t, text, plain, "the change that follows from an answer in Forma is not made ("+q.Name)
			if strings.Contains(text, "is not decided") {
				t.Errorf("it is decided:\n%s", text)
			}
		}
		notReady(t, w, repo)
		term := w.begin(repo)
		says(t, term, "Decided: "+sayIt)
		if strings.Contains(flat(term.Text()), plain) {
			t.Error("this build is the one that drafts it")
		}
		approve(term)
		term.Wait("Approve to start.")
		approve(term)
		term.Exit()
		if got := w.result(repo); !got.Review.Ready {
			t.Errorf("%+v\n%s", got, flat(term.Text()))
		}
	})
}

// A decision holds while the specs say what they said: another form of a node's
// file is no change of them.
func TestADecisionSurvivesAnotherForm(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model")))})
	folder, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	w.build(t, repo, "Waiting for you: 1 decision in Forma")
	q := w.open(folder, "question")
	w.answers(folder, q, leave)
	file := filepath.Join(folder, "graph", partID(0), "node.json")
	neat, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(neat, &m); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	w.run(folder, "git", "commit", "-q", "-a", "-m", "another form")
	// For Forma it is another design, so the branch is reviewed again.
	holds(t, w.build(t, repo, "Nothing was built now"), "Review: no blocking finding.", "Turned down before", q.Name)
	if got := w.result(repo); !got.Review.Ready || len(w.records(folder)) != 1 {
		t.Errorf("%+v %+v", got, w.records(folder))
	}
	// And the next review, in other words.
	w.replies(fakehost.Replies{Reviews: reviews(found(repeating(silent("Nothing says what a model is", "shelf.model"), q.Name)))})
	w.addPart(folder, 1, "clock")
	holds(t, w.build(t, repo, "Built: shelf.clock"), "Review: no blocking finding.", "Turned down before", q.Name)
	if got := w.result(repo); !got.Review.Ready || len(w.records(folder)) != 1 {
		t.Errorf("%+v %+v", got, w.records(folder))
	}
}
