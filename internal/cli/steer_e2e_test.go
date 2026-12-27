//go:build darwin || linux

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/faketerm"
)

// between is a blocking finding that two units do not fit together.
func between(title string, units ...string) map[string]any {
	return map[string]any{"units": units, "blocking": true, "title": title, "detail": "They do not fit.",
		"evidence": []any{map[string]any{"file": units[0] + ".txt", "what": "its line"}}, "quote": "", "plan": ""}
}

func silent(title, unit string) map[string]any {
	f := aboutDesign(unit)
	f["title"] = title
	return f
}

func repeating(f map[string]any, name string) map[string]any {
	f["repeats"] = name
	return f
}

// asks is what Forma holds open.
type asks struct{ ID, Name, Kind, Text, Status, Answer, Notes, Recommend string }

// records are the questions and proposals of the project, in Forma's order.
func (w *world) records(folder string) (out []asks) {
	w.t.Helper()
	var all struct{ Nodes []asks }
	if err := json.Unmarshal([]byte(w.forma(folder, "query", folder, "status")), &all); err != nil {
		w.t.Fatal(err)
	}
	for _, n := range all.Nodes {
		if n.Kind != "question" && n.Kind != "proposal" {
			continue
		}
		var r struct{ Records []asks }
		if err := json.Unmarshal([]byte(w.forma(folder, "query", folder, "record", n.ID)), &r); err != nil || len(r.Records) != 1 {
			w.t.Fatal(err, r)
		}
		out = append(out, r.Records[0])
	}
	return out
}

// open is the one open record of a kind.
func (w *world) open(folder, kind string) asks {
	w.t.Helper()
	var out []asks
	for _, r := range w.records(folder) {
		if r.Kind == kind && r.Status == "open" {
			out = append(out, r)
		}
	}
	if len(out) != 1 {
		w.t.Fatalf("%d open of kind %s: %+v", len(out), kind, w.records(folder))
	}
	return out[0]
}

// answers answers a question and commits it, as the person does.
func (w *world) answers(folder string, q asks, option string) {
	w.t.Helper()
	w.forma(folder, "record", "--answer", option, folder, q.Name, "answered")
	// Specs that were written while it was open list it.
	w.forma(folder, "spec", folder)
	w.run(folder, "git", "add", "--all")
	w.run(folder, "git", "commit", "-q", "-m", "answer")
}

func (w *world) build(t *testing.T, repo, want string, args ...string) string {
	t.Helper()
	term := w.begin(repo, args...)
	approve(term)
	finished(t, term, want)
	return flat(term.Text())
}

// shows opens the screen and waits for a text in it.
func (w *world) shows(t *testing.T, dir, text string) {
	t.Helper()
	term := faketerm.Start(t, w.lgsIn(dir))
	term.Wait(text)
	term.Send("q")
	if code := term.Exit(); code != ExitOK {
		t.Error("the screen ended with", code)
	}
}

func holds(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
}

const (
	leave = "Leave the design as it is: the finding is turned down."
	sayIt = "Say it in the design."
)

// A second look says of units that do not fit whether the code of one breaks
// its spec: that is patched in the same round. What the design has to say is
// asked in Forma after the rounds, and the run ends waiting.
func TestWhatTheDesignMustSayIsAskedInForma(t *testing.T) {
	changed := fakehost.Second{Is: "conflict", Question: "Does the clock tell the day?", Options: []string{"Tell it."}, Recommend: 1,
		Undo: "cheap", Edits: []fakehost.Edit{{Node: "shelf.clock", Manifest: map[string]any{"intent": "It is a clock with the day."}}}, Why: "The specs differ."}
	r := fakehost.Replies{Patch: patched("shelf.model"),
		Reviews: reviews(found(between("Code is wrong", "shelf.model", "shelf.clock"), between("Specs differ", "shelf.clock", "shelf.model"),
			between("Nobody says", "shelf.model", "shelf.clock"), silent("The model is silent", "shelf.model")), found()),
		Second: map[string][]fakehost.Second{
			"Code is wrong": {{Read: []map[string]string{{"repository": "desk", "path": "shelf.model.txt"}}, Is: "gap"},
				{Is: "code", Unit: "shelf.model", Quote: "`test -f shelf.model.txt` succeeds", Plan: "PLAN: rewrite the line."}},
			"Specs differ": {changed},
			// A line that is in no spec makes it no matter of the code.
			"Nobody says": {{Is: "code", Unit: "shelf.model", Quote: "A line of no spec.", Plan: "PLAN: none"}},
		}}
	w := newInstall(t, r)
	folder, repo := w.shelf(part{name: "model"}, part{name: "clock"})
	w.wrapHost()
	// The person's own work in the project's folder stays out of every commit.
	w.write(".legatus/forma/projects/desk/mine.txt", "mine\n")
	before := w.head(folder)
	text := w.build(t, repo, "Waiting for you: 3 decisions in Forma")
	holds(t, text, "Patched shelf.model", "not ready to merge", "For you to decide in Forma:", "Does the clock tell the day?",
		"What is meant?", "lgs forma record --answer '<option>'", " accepted", " rejected", "Then run lgs build again")
	if got := w.commits(repo); strings.Count(got, "shelf.model") != 2 || strings.Count(got, "shelf.clock") != 1 {
		t.Error(got)
	}
	if n, m := len(w.given("check")), len(w.given("question")); n != 4 || m != 1 {
		t.Error(n, "looks between units and", m, "at one unit")
	}
	if len(w.given("patch")) != 1 {
		t.Error(len(w.given("patch")), "patches")
	}
	records := w.records(folder)
	if len(records) != 3 {
		t.Fatalf("%+v", records)
	}
	p := w.open(folder, "proposal")
	holds(t, p.Text, "Specs differ", "shelf.clock, shelf.model", "Found at: desk ")
	for _, q := range records {
		if q.Kind == "question" {
			holds(t, w.forma(folder, "query", folder, "record", q.ID), leave)
		}
	}
	if left := strings.TrimSpace(w.run(folder, "git", "status", "--porcelain")); left != "?? mine.txt" {
		t.Error(left)
	}
	if got := w.run(folder, "git", "diff", "--name-only", before, "HEAD"); strings.Contains(got, "mine") || strings.Contains(got, "DROP") {
		t.Error(got)
	}
	if got := w.result(repo); got.State != "waiting" || len(got.Waiting) != 3 || got.Review.Ready {
		t.Errorf("%+v", got)
	}
	os.Remove(filepath.Join(folder, "mine.txt"))
	// While they are open the design is not green, and nothing is asked twice.
	out, err := w.lgsIn(repo, "build").CombinedOutput()
	if err == nil {
		t.Error("built with open questions:", string(out))
	}
	holds(t, flat(string(out)), p.Name, "Forma's queue")
	if len(w.records(folder)) != 3 {
		t.Error(w.records(folder))
	}
	w.shows(t, repo, "3 to decide")

	// An accepted change makes its units stale: they are built again, and the
	// whole branch is reviewed.
	for _, q := range records {
		if q.Kind == "question" {
			w.answers(folder, q, leave)
		}
	}
	w.forma(folder, "record", folder, p.Name, "accepted")
	w.forma(folder, "spec", folder)
	w.commitDesign(folder)
	w.shows(t, repo, "can go on")
	text = w.build(t, repo, "Built: shelf.clock")
	holds(t, text, "Review: no blocking finding.")
	if strings.Contains(text, "Waiting for you") {
		t.Error(text)
	}
}

// A question whose finding the person turned down blocks nothing, also when a
// review says it in other words, until the spec of its unit changes.
func TestAFindingThatWasTurnedDown(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model")))})
	folder, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	w.build(t, repo, "Waiting for you: 1 decision in Forma")
	q := w.open(folder, "question")
	w.answers(folder, q, leave)

	// The recorded review says its verdict again, and no model is asked.
	turns := len(w.given("review"))
	text := w.build(t, repo, "The recorded review stands.")
	holds(t, text, "Review: no blocking finding.", "Turned down before", q.Name)
	if len(w.given("review")) != turns {
		t.Error("a review was paid for again")
	}
	if out := flat(w.run(repo, w.lgs, "build")); !strings.Contains(out, "nothing to build") || !strings.Contains(out, "no blocking finding") {
		t.Error(out)
	}

	// Another review, which finds the same in other words.
	w.replies(fakehost.Replies{Reviews: reviews(found(repeating(silent("Nothing says what a model is", "shelf.model"), q.Name)))})
	w.addPart(folder, 1, "clock")
	text = w.build(t, repo, "Built: shelf.clock")
	holds(t, text, "Review: no blocking finding.", "Turned down before", "Nothing says what a model is", q.Name)
	reviewed := w.given("review")
	told := 0
	for _, prompt := range reviewed {
		if strings.Contains(prompt, `"decisions"`) && strings.Contains(prompt, `"status":"turned down"`) {
			told++
		}
	}
	if told != 1 || len(w.records(folder)) != 1 {
		t.Error(told, "reviewers were told;", w.records(folder))
	}

	// The spec of the unit is another now: the decision was not about it.
	w.node(folder, partID(0), "library", "model", deskSystem, map[string]any{"intent": "It is another model.",
		"pattern": map[string]any{"name": "plain", "version": "1"}, "exposes": []any{map[string]any{"names": []string{"model"}}},
		"invariants": []string{"`test -f shelf.model.txt` succeeds"}})
	w.commitDesign(folder)
	text = w.build(t, repo, "Waiting for you: 1 decision in Forma")
	holds(t, text, "not ready to merge: 1 blocking finding", "Built: shelf.model")
	if again := w.open(folder, "question"); again.Name == q.Name {
		t.Error("the same question again:", again.Name)
	}
}

// An answer that changes the design has its change drafted before anything is
// built, and nothing is built around one that is not accepted.
func TestAnAnswerIsFollowedBeforeABuild(t *testing.T) {
	r := fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model")), found()),
		Answers: []fakehost.CatchUp{{Why: "It was answered.", Edits: []fakehost.Edit{{Node: "shelf.model",
			Manifest: map[string]any{"intent": "It is a model, and says so."}}}}}}
	w := newInstall(t, r)
	folder, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	w.build(t, repo, "Waiting for you: 1 decision in Forma")
	q := w.open(folder, "question")

	// A part of the design that the question is not about still builds, and the
	// branch it joins is not ready.
	w.addPart(folder, 1, "clock")
	text := w.build(t, repo, "Built: shelf.clock", "shelf.clock")
	holds(t, text, "Waiting for you: 1 decision in Forma", "what was asked in Forma is not decided ("+q.Name+")")
	if len(w.records(folder)) != 1 {
		t.Error(w.records(folder))
	}

	w.answers(folder, q, sayIt)
	head, built := w.head(folder), w.commits(repo)

	term := w.begin(repo)
	says(t, term, "first a model drafts the change of the design", "Decided: "+sayIt, "It is a model, and says so.")
	pages := func() {
		for range 4 {
			term.Send("\x1b[6~")
		}
	}
	pages()
	// A reason asks for another draft, which is told of it.
	decide(term, false, "say it shorter")
	for end := time.Now().Add(time.Minute); len(w.given("answers")) < 2 && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
	}
	if drafts := strings.Join(w.given("answers"), "\n"); strings.Count(drafts, "say it shorter") != 1 {
		t.Error("the reason did not reach another draft")
	}
	time.Sleep(3 * time.Second) // forma checks the draft before it is shown
	pages()
	decide(term, false, "")
	finished(t, term, "Nothing was built: the change of the design that follows from what you decided is not made")
	if w.head(folder) != head || w.commits(repo) != built {
		t.Error("something was changed:", w.head(folder), w.commits(repo))
	}

	// The next build drafts it again; then it plans and asks its own question.
	term = w.begin(repo)
	says(t, term, "Decided: "+sayIt)
	approve(term)
	term.Wait("Approve to start.")
	approve(term)
	finished(t, term, "Built: shelf.model")
	says(t, term, "Review: no blocking finding.")
	if n := len(w.given("answers")); n != 3 {
		t.Error(n, "drafts")
	}
	if got := w.commits(repo); got != "shelf.model shelf.clock shelf.model" {
		t.Error(got)
	}
	if left := w.run(folder, "git", "status", "--porcelain"); left != "" {
		t.Error(left)
	}
	if out := flat(w.run(repo, w.lgs, "build")); !strings.Contains(out, "nothing to build") {
		t.Error(out)
	}
}

// A second look that is lost, or answers in another shape, leaves the finding
// to the person in fixed words: it never reaches a builder.
func TestALostSecondLook(t *testing.T) {
	for _, fails := range []string{fakehost.FailsDies, fakehost.FailsShape} {
		t.Run(fails, func(t *testing.T) {
			w := newInstall(t, fakehost.Replies{Reviews: reviews(found(between("They differ", "shelf.model", "shelf.clock"))),
				Second: map[string][]fakehost.Second{"They differ": {{Fails: fails}}}})
			folder, repo := w.shelf(part{name: "model"}, part{name: "clock"})
			w.wrapHost()
			text := w.build(t, repo, "Waiting for you: 1 decision in Forma")
			holds(t, text, "had no second look that gave an answer")
			if len(w.given("patch")) != 0 {
				t.Error("it reached a builder")
			}
			holds(t, w.open(folder, "question").Text, "What is meant here: They differ?")
		})
	}
}

// The daemon dies once Forma has the question and before the run knows: it is
// asked once.
func TestAQuestionIsAskedOnceOverAKilledDaemon(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model"),
		between("Specs differ", "shelf.model", "shelf.clock"))), Second: map[string][]fakehost.Second{
		"Specs differ": {{Is: "conflict", Question: "Which?", Undo: "cheap", Edits: []fakehost.Edit{{Node: "shelf.clock",
			Manifest: map[string]any{"intent": "It is another clock."}}}}}}})
	folder, repo := w.shelf(part{name: "model"}, part{name: "clock"})
	w.wrapAsk()
	term := w.begin(repo)
	w.arm()
	approve(term)
	w.held()
	w.killDaemon()
	finished(t, term, "Waiting for you: 2 decisions in Forma")
	if records := w.records(folder); len(records) != 2 {
		t.Errorf("%+v", records)
	}
	if left := w.run(folder, "git", "status", "--porcelain"); left != "" {
		t.Error(left)
	}
}

// wrapAsk makes forma wait, while root/hold is there, after it wrote a question
// or a proposal in the project.
func (w *world) wrapAsk() {
	w.t.Helper()
	w.write("hook-forma", "case \"$1 $2\" in 'ask --json'|'propose --base') '"+os.Getenv("LGS_E2E_FORMA")+"' \"$@\"; code=$?\n"+
		"if rm '"+w.root+"/hold' 2>/dev/null; then echo x >'"+w.root+"/held'; sleep 4; fi; exit $code ;; esac\n")
}
