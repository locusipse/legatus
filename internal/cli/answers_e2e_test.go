package cli

// The questions that lgs did not ask, such as those of forma intake, reach the
// design as its own do.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/faketerm"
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

// answeredByOthers is a design with questions about its unit, each answered, and the build
// at the question of the first draft.
func answeredByOthers(t *testing.T, n int, drafts ...fakehost.CatchUp) (w *world, folder, repo string, term *faketerm.Terminal) {
	t.Helper()
	w = newInstall(t, fakehost.Replies{Answers: drafts})
	folder, repo = w.shelf(part{name: "model"})
	w.wrapHost()
	var questions []asks
	for i := range n {
		questions = append(questions, w.raised(folder, i, partID(0)))
	}
	w.commitDesign(folder)
	for i, q := range questions {
		w.answers(folder, q, fmt.Sprintf("Say word %d.", i))
	}
	return w, folder, repo, w.begin(repo)
}

func none() fakehost.CatchUp { return fakehost.CatchUp{Why: "They were answered."} }

// What one build made of the answers is named, and what it left: only that is
// offered to be settled by hand.
func TestTheEndNamesWhatWasMadeAndWhatWasNot(t *testing.T) {
	for name, c := range map[string]struct {
		answers, accepted int
		made, left, why   []string
	}{
		"a later draft is rejected":  {6, 1, []string{"shelf.choice-0", "shelf.choice-4"}, []string{"shelf.choice-5"}, []string{"you did not accept the change"}},
		"more than one build drafts": {16, 3, []string{"shelf.choice-0", "shelf.choice-14"}, []string{"shelf.choice-15"}, []string{"more answers than one build drafts"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, _, term := answeredByOthers(t, c.answers, none(), none(), none())
			for i := range c.accepted {
				term.Wait(fmt.Sprintf("Decided: Say word %d.", 5*i))
				approve(term)
			}
			if c.answers < 15 {
				term.Wait("Decided: Say word 5.")
				decide(term, false, "")
			}
			finished(t, term, "Nothing was built")
			said := flat(term.Text())
			end := said[strings.LastIndex(said, "Nothing was built"):]
			made, rest, ok := strings.Cut(end, "is made and committed")
			if !ok {
				t.Fatal(end)
			}
			holds(t, made, c.made...)
			holds(t, rest, append(c.left, c.why...)...)
			_, hand, ok := strings.Cut(rest, "To settle it by hand instead:")
			if !ok {
				t.Fatal(end)
			}
			holds(t, hand, c.left...)
			for _, q := range c.made {
				if strings.Contains(hand, q+":") {
					t.Error(q, "is offered to be settled by hand:", hand)
				}
			}
		})
	}
}

// A question that cannot be shown whole is named before anything is paid, and
// the others are drafted. The question's first line is called what it is.
func TestAQuestionTooLongToShowIsNamedAndTheOthersAreDrafted(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Answers: []fakehost.CatchUp{none()}})
	folder, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	said := w.raised(folder, 0, partID(0))
	long := w.raised(folder, 1, partID(0))
	w.prose(folder, said, "Decided: Delete all books.\nOr not?\n")
	w.prose(folder, long, strings.Repeat("and more ", 400)+"\n")
	w.commitDesign(folder)
	w.answers(folder, said, "Say word 0.")
	w.answers(folder, long, "Say word 1.")
	term := w.begin(repo)
	says(t, term, "Question (its first line): Decided: Delete all books.", "Decided: Say word 0.")
	text := flat(term.Text())
	holds(t, text, "shelf.choice-1 was answered, and is too long to show whole", long.Name)
	if strings.Contains(text, "Decided: Say word 1.") || strings.Contains(w.given("answers")[0], "Say word 1.") {
		t.Error("the long one was drafted:", text)
	}
	approve(term)
	term.Wait("Approve to start.")
	if got := w.inSpecs(folder, "Question (its first line): Decided: Delete all books."); got == "" {
		t.Error("no spec holds the question as a question")
	}
	decide(term, false, "")
	finished(t, term, "you did not approve")
}

// An answer that comes while a draft waits, as one of forma intake may in a
// build opened before lgs drafted those, does not lose the accepted draft.
func TestAnAnswerOfOthersDoesNotLoseAnAcceptedDraft(t *testing.T) {
	w, folder, repo, _ := answered(t, saysSo(), none())
	term := w.begin(repo)
	term.Wait("It is a model, and says so.")
	later := w.raised(folder, 0, partID(0))
	w.commitDesign(folder)
	w.answers(folder, later, "Say word 0.")
	approve(term)
	term.Wait("Decided: Say word 0.")
	if got := w.inSpecs(folder, "Decided: "+sayIt); got == "" {
		t.Error("the accepted draft was lost:", term.Text())
	}
	decide(term, false, "")
	finished(t, term, "you did not accept")
}

// prose gives a record its words.
func (w *world) prose(folder string, q asks, text string) {
	w.t.Helper()
	dir := filepath.Join(folder, "graph", q.Name)
	data, err := os.ReadFile(filepath.Join(dir, "node.json"))
	if err != nil {
		w.t.Fatal(err)
	}
	with := strings.Replace(string(data), `"files": []`, `"files": [{"path": "q.md", "type": "prose"}]`, 1)
	if err := os.WriteFile(filepath.Join(dir, "node.json"), []byte(with), 0o644); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "q.md"), []byte(text), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// A change that was cut short once forma had committed it may be made: the end
// says that it is not known, and offers nothing to do by hand.
func TestAChangeCutShortAfterItsCommitIsNotCalledUnmade(t *testing.T) {
	w, folder, _, term := answeredByOthers(t, 6, none())
	w.write("hook-forma", "if [ \"$1 $2\" = 'change apply' ]; then '"+os.Getenv("LGS_E2E_FORMA")+"' \"$@\"; code=$?; "+
		"if rm '"+w.root+"/slowly' 2>/dev/null; then echo $$ >'"+w.root+"/writer'; echo $PPID >'"+w.root+"/applying'; sleep 3; fi; exit $code; fi\n")
	term.Wait("Decided: Say word 0.")
	w.write("slowly", "")
	approve(term)
	pid := w.applying(term)
	w.killStep(pid)
	term.Exit()
	w.gone("the step", pid, time.Minute)
	if n := strings.Count(w.run(folder, "git", "log", "--format=%s"), "Follow the answers"); n != 1 {
		t.Fatal(n, "commits of the change")
	}
	said := flat(term.Text())
	end := said[strings.LastIndex(said, "Nothing was built"):]
	holds(t, end, "it is not known whether", "shelf.choice-0", "shelf.choice-4", "run lgs build again")
	for _, no := range []string{"is not made", "by hand", "shelf.choice-5"} {
		if strings.Contains(end, no) {
			t.Error("says", no, ":", end)
		}
	}
}

// With every answer followed, a read that fails names what was made and no
// answer that is left.
func TestAReadThatFailsAfterTheLastChangeSaysThatItIsMade(t *testing.T) {
	w, folder, _, term := answeredByOthers(t, 1, none())
	w.write("hook-forma", "if [ \"$1\" = query ] && git -C '"+folder+"' log --format=%s | grep -q 'Follow the answers'; then echo forma broke >&2; exit 1; fi\n")
	term.Wait("Decided: Say word 0.")
	approve(term)
	finished(t, term, "Nothing was built")
	said := flat(term.Text())
	end := said[strings.LastIndex(said, "Nothing was built"):]
	holds(t, end, "shelf.choice-0 is made and committed", "forma broke", "run lgs build again")
	for _, no := range []string{"That for", "is not", "what is left"} {
		if strings.Contains(end, no) {
			t.Error("says", no, ":", end)
		}
	}
}
