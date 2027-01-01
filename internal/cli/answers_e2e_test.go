package cli

// The questions that lgs did not ask, such as those of forma intake, reach the
// design as its own do.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakehost"
)

// raised writes a question about a node, as forma intake leaves one.
func (w *world) raised(folder string, n int, about string) asks {
	w.t.Helper()
	name := fmt.Sprintf("choice-%d", n)
	w.node(folder, fmt.Sprintf("Q-00000000-0000-7000-8000-%012d", n), "question", name, deskSystem,
		map[string]any{"status": "open", "undo": "cheap", "about": []string{about},
			"options": []string{fmt.Sprintf("Say word %d.", n), "Do not."}, "recommend": fmt.Sprintf("Say word %d.", n)})
	return asks{Name: fmt.Sprintf("Q-00000000-0000-7000-8000-%012d", n)}
}

// Six answers are two drafts: the first says what waits, and the build comes
// after both. What a decision cites is not drafted again.
func TestAnswersThatLgsDidNotAskReachTheDesign(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Answers: []fakehost.CatchUp{saysSo(), {Why: "They were answered."}}})
	folder, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	var questions []asks
	for n := range 6 {
		about := partID(0)
		if n == 5 {
			about = deskSystem // of no unit
		}
		questions = append(questions, w.raised(folder, n, about))
	}
	w.commitDesign(folder)
	for n, q := range questions {
		w.answers(folder, q, fmt.Sprintf("Say word %d.", n))
	}
	term := w.begin(repo)
	says(t, term, "Decided: Say word 0.", "Decided: Say word 4.", "1 more answered question is not in this change")
	if strings.Contains(flat(term.Text()), "Say word 5.") {
		t.Error("the sixth is in the first draft:", term.Text())
	}
	approve(term)
	term.Wait("Decided: Say word 5.")
	approve(term)
	term.Wait("Approve to start.")
	approve(term)
	finished(t, term, "Built: shelf.model")
	if got := w.inSpecs(folder, "Decided: Say word 0."); got == "" {
		t.Error("no spec holds the first decision")
	}
	if n := len(w.given("answers")); n != 2 {
		t.Error(n, "drafts")
	}
	out, _ := w.tries(repo)
	if strings.Contains(out, "a model drafts the change") || len(w.given("answers")) != 2 {
		t.Error("drafted again:", out)
	}
}

// With a gap in the design nothing is drafted, so nothing is paid.
func TestAnAnswerBesideAGapCostsNothing(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Answers: []fakehost.CatchUp{saysSo()}})
	folder, repo := w.shelf(part{name: "model"})
	q := w.raised(folder, 0, partID(0))
	w.node(folder, partID(1), "library", "lamp", deskSystem, map[string]any{"intent": "It is a lamp."})
	w.commitDesign(folder)
	w.answers(folder, q, "Say word 0.")
	out, ok := w.tries(repo)
	if ok || len(w.given("answers")) != 0 {
		t.Fatal(out)
	}
	holds(t, out, "is not green", "lamp")
}
