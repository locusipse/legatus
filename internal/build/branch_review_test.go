//go:build darwin || linux

package build

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// reviewed builds the unit model with these files, and these links, and gives
// the scope of a review of the branch.
func (b *bench) reviewed(files, links map[string]string) []any {
	b.t.Helper()
	b.plan("model")
	worktree := b.step("prepare", "model")["worktree"].(string)
	for name, to := range links {
		if err := os.Symlink(to, filepath.Join(worktree, name)); err != nil {
			b.t.Fatal(err)
		}
	}
	b.built("model", files, `[]`)
	return b.review("scope", nil)["scope"].([]any)
}

// review runs a step of the review.
func (b *bench) review(name string, more map[string]any) map[string]any {
	b.t.Helper()
	input := map[string]any{"project": "PRJ-app", "graph": b.graph, "branch": b.branch}
	for k, v := range more {
		input[k] = v
	}
	var out strings.Builder
	data, err := json.Marshal(input)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := b.tools.Step(b.t.Context(), "review-"+name, strings.NewReader(string(data)), &out); err != nil {
		b.t.Fatal(name, err)
	}
	var answer map[string]any
	if err := json.Unmarshal([]byte(out.String()), &answer); err != nil {
		b.t.Fatal(err, out.String())
	}
	return answer
}

func (b *bench) look(scope []any, read ...ref) reviewTask {
	b.t.Helper()
	answer := b.review("look", map[string]any{"scope": scope, "read": read})
	var task reviewTask
	text, ok := answer["task"].(string)
	if !ok || json.Unmarshal([]byte(text), &task) != nil {
		b.t.Fatalf("look: %v", answer)
	}
	return task
}

func (b *bench) notShown(scope []any, read ...ref) string {
	b.t.Helper()
	var out []string
	for _, v := range b.review("settle", map[string]any{"scope": scope, "read": read, "findings": []any{}})["not_shown"].([]any) {
		out = append(out, v.(string))
	}
	return strings.Join(out, ", ")
}

// The reviewer is given the difference of the whole branch, the specs of the
// units on it and what their evals gave, and nothing of the builder's.
func TestWhatAReviewerIsGiven(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.reviewed(map[string]string{"model.txt": "the model\n"}, nil)
	// The next build's units are on the branch with those of the first.
	b.plan("")
	b.built("search", map[string]string{"search.txt": "find\n"}, searchVerdicts)
	b.statuses()
	answer := b.review("scope", nil)
	if answer["turns"] != float64(reviewTurns) || answer["tips"].(map[string]any)["desk"] != gitIn(t, b.code, "rev-parse", b.branch) {
		t.Fatalf("scope: %v", answer)
	}
	task := b.look(answer["scope"].([]any))
	r := task.Repositories[0]
	if task.Task != "review" || !slices.Equal(r.Changed, []string{"model.txt", "search.txt"}) || !strings.Contains(r.Diff, "+the model") ||
		!strings.Contains(r.Diff, "+find") || len(r.LeftOut) != 0 {
		t.Fatalf("repository: %+v", r)
	}
	if len(task.Units) != 2 || task.Units[0].Unit != "model" || task.Units[0].Spec != "# model\n" || task.Units[1].Unit != "search" ||
		task.Units[0].Evals[0].Status != StatusPass {
		t.Fatalf("units: %+v", task.Units)
	}
}

// What is opened is read from the commit, never from the disk, and a path that
// is not a file of the commit is refused and said.
func TestWhatAReviewerMayNotOpen(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	outside := filepath.Join(b.root, "secret")
	if err := os.WriteFile(outside, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scope := b.reviewed(map[string]string{"model.txt": "committed\n", "sub/a.txt": "a\n"},
		map[string]string{"abs": outside, "up": "../secret", "in": "model.txt", "dir": "sub"})
	// The person's checkout holds what the commit does not.
	for name, content := range map[string]string{"model.txt": "on disk\n", "untracked.txt": "untracked\n"} {
		if err := os.WriteFile(filepath.Join(b.code, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{
		outside: "not a plain path", "../secret": "not a plain path", "sub/../model.txt": "not a plain path", "": "not a plain path",
		"abs": "leads outside", "up": "leads outside", "in": `a link: open "model.txt"`, "dir/a.txt": `a link: open "sub/a.txt"`,
		"untracked.txt": "not in the commit", "model.txt/x": "not in the commit", "sub": "a folder", ".git/config": "not in the commit",
	}
	var read []ref
	for name := range want {
		read = append(read, ref{"desk", name})
	}
	read = append(read, ref{"desk", "model.txt"}, ref{"other", "model.txt"}, ref{"", "nothing"}, ref{"", "model"})
	task := b.look(scope, read...)
	for _, o := range task.Opened {
		switch {
		case o.Repository == "other":
			if !strings.Contains(o.Missing, "no repository") {
				t.Errorf("%+v", o)
			}
		case o.Repository == "" && o.Path == "model":
			if o.Content != "# model\n" {
				t.Errorf("%+v", o)
			}
		case o.Repository == "":
			if !strings.Contains(o.Missing, "no unit") {
				t.Errorf("%+v", o)
			}
		case o.Path == "model.txt":
			if o.Content != "committed\n" || o.Missing != "" {
				t.Errorf("%+v", o)
			}
		default:
			if o.Content != "" || !strings.Contains(o.Missing, want[o.Path]) {
				t.Errorf("%q: %+v", o.Path, o)
			}
		}
	}
	if len(task.Opened) != len(want)+4 {
		t.Error(task.Opened)
	}
}

// state is all of a repository that a write, a command or a commit would change.
func state(t *testing.T, repo string) string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(filepath.Join(repo, ".git"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, path+" "+info.ModTime().String())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(files, "\n")
}

// No step of a review writes a repository, runs a command of an eval or makes a
// commit.
func TestAReviewWritesNothing(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	mark := filepath.Join(b.root, "ran")
	b.unit("model").Evals = append(b.unit("model").Evals, command(modelID+":invariant:2", "touch "+mark))
	b.save()
	scope := b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	before := state(t, b.code)
	b.review("scope", nil)
	b.look(scope, ref{"desk", "model.txt"})
	b.review("settle", map[string]any{"scope": scope, "findings": []any{}})
	if after := state(t, b.code); after != before {
		t.Errorf("the repository changed:\n%s\nwas\n%s", after, before)
	}
	if _, err := os.Stat(mark); !os.IsNotExist(err) {
		t.Error("a command of an eval ran")
	}
}

// A difference that does not fit names what is left out, which can be opened,
// and the review says what it was not shown.
func TestADifferenceThatDoesNotFit(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	large := strings.Repeat("a line of the file\n", 2000) // 38 KB
	files := map[string]string{"model.txt": "m\n", "a.txt": large, "b.txt": large, "c.txt": large, "d.txt": large,
		"huge.txt": strings.Repeat(large, 8), "bin": "\x00\x01"}
	scope := b.reviewed(files, nil)
	r := b.look(scope).Repositories[0]
	if !slices.Equal(r.LeftOut, []string{"bin", "c.txt", "d.txt", "huge.txt"}) || len(r.Changed) != 7 || len(r.Diff) > reviewDiff {
		t.Fatalf("%v of %v, %d bytes", r.LeftOut, r.Changed, len(r.Diff))
	}
	if got := b.notShown(scope); got != "desk: bin, desk: c.txt, desk: d.txt, desk: huge.txt" {
		t.Error(got)
	}
	read := []ref{{"desk", "c.txt"}, {"desk", "huge.txt"}, {"desk", "d.txt"}}
	task := b.look(scope, read...)
	if task.Opened[0].Content != large || !strings.Contains(task.Opened[1].Missing, "too large") || task.Opened[2].Content != large {
		t.Fatalf("%.200v", task.Opened)
	}
	if got := b.notShown(scope, read...); got != "desk: bin, desk: huge.txt" {
		t.Error(got)
	}
	// All a review may open, over its turns.
	read = []ref{{"desk", "a.txt"}, {"desk", "b.txt"}, {"desk", "c.txt"}, {"desk", "model.txt"}}
	task = b.look(scope, read...)
	if task.Opened[1].Content != large || task.Opened[2].Missing != noRoom || task.Opened[3].Content != "m\n" {
		t.Fatalf("%v %v", task.Opened[2], task.Opened[3].Missing)
	}
	lines := b.review("settle", map[string]any{"scope": scope, "read": read, "findings": []any{}})["lines"].([]any)
	if said := lines[len(lines)-1].(string); !strings.HasPrefix(said, "The review was not shown: ") || !strings.Contains(said, "desk: c.txt") {
		t.Error(lines)
	}
}

// Code, not the reviewer, says whether a finding is about the code.
func TestWhatAFindingCountsAs(t *testing.T) {
	t.Parallel()
	specs := map[string]string{"model": "# model\n\n- A book is   never\nlost.\n", "search": "# search\n\n- Search never writes.\n"}
	for _, x := range []struct {
		units []string
		quote string
		kind  string
		note  string
	}{
		{[]string{"model"}, "A book is never lost.", KindCode, ""},
		{[]string{"model", "model"}, "A  book is never lost.", KindCode, ""},
		{[]string{"model"}, "A book is never found.", KindDesign, "not in the spec of model"},
		{[]string{"model"}, "A book is never lost!", KindDesign, "not in the spec"},
		{[]string{"model"}, "a book is never lost.", KindDesign, "not in the spec"},
		{[]string{"model"}, "Search never writes.", KindDesign, "not in the spec of model"},
		{[]string{"model"}, "", KindDesign, ""},
		{[]string{"model"}, "  \n ", KindDesign, ""},
		{[]string{"model"}, "A book is", KindDesign, ""},
		{[]string{"model"}, "\"A book is never lost.\"", KindCode, ""},
		{[]string{"model"}, "`A book is never lost.`", KindCode, ""},
		{[]string{"model"}, "\u201cA book is never lost.\u201d", KindCode, ""},
		{[]string{"model"}, "\"a b c d e\" . , ; : - | = * #", KindDesign, ""},
		{[]string{"model", "search"}, "A book is never lost.", KindBetween, ""},
		{[]string{"model", "loans"}, "A book is never lost.", KindDesign, "loans, which this review holds no unit of"},
		{[]string{"loans"}, "A book is never lost.", KindDesign, "loans"},
		{nil, "A book is never lost.", KindDesign, ""},
	} {
		got := judged(Finding{Units: x.units, Quote: x.quote, Title: "t\nu", Kind: KindCode}, specs)
		if got.Kind != x.kind || (x.note == "") != (got.Note == "") || !strings.Contains(got.Note, x.note) || got.Title != "t u" {
			t.Errorf("%v %q: %+v", x.units, x.quote, got)
		}
		if slices.Contains(got.Units, "loans") {
			t.Errorf("an unknown unit is kept: %v", got.Units)
		}
	}
}

// A quote is whole words of one line or paragraph of the spec, never a heading
// or the rulings of a table.
func TestWhatIsNoQuote(t *testing.T) {
	t.Parallel()
	spec := map[string]string{"m": "# model\n\n## Invariants of the whole model\n\n- A book is never lost.\n- Search never writes to the shelf,\n  and a loan never does.\n\n" +
		"| name of it | what it holds |\n|------------|---------------|\n\nThe shelf keeps every book\nthat was given to it.\n\nNothing else is kept there.\n"}
	for quote, kind := range map[string]string{
		"## Invariants of the whole model":            KindDesign,
		"Invariants of the whole model":               KindDesign,
		"|------------|---------------|":              KindDesign,
		"ook is never lost":                           KindDesign,
		"A book is never los":                         KindDesign,
		"lost. - Search never writes":                 KindDesign,
		"that was given to it. Nothing else is kept":  KindDesign,
		"- A book is never lost.":                     KindCode,
		"A book is never lost":                        KindCode,
		"writes to the shelf, and a loan never does.": KindCode,
		"keeps every book that was given to it":       KindCode,
		"| name of it | what it holds |":              KindCode,
	} {
		if got := judged(Finding{Units: []string{"m"}, Quote: quote}, spec); got.Kind != kind {
			t.Errorf("%q: %s %s", quote, got.Kind, got.Note)
		}
	}
}

// The blocking findings are listed first, and one says that the branch is not
// ready to merge.
func TestTheBlockingFindingsAreSaidFirst(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	scope := b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	finding := func(title string, blocking bool) map[string]any {
		return map[string]any{"units": []string{"model"}, "blocking": blocking, "title": title, "detail": "d",
			"evidence": []any{map[string]any{"file": "model.txt", "what": "it"}}, "quote": ""}
	}
	b.record()
	got := b.review("settle", map[string]any{"scope": scope, "recorded_tips": b.tips, "findings": []any{finding("small", false), finding("large", true)}})
	var lines []string
	for _, l := range got["lines"].([]any) {
		lines = append(lines, l.(string))
	}
	said := strings.Join(lines, "\n")
	if got["ready"] != false || got["findings"].([]any)[0].(map[string]any)["title"] != "large" ||
		!strings.HasPrefix(said, "Review: the branch is not ready to merge: 1 blocking finding.\nBlocking:\n- large (about the design: model)") ||
		strings.Index(said, "Other findings:\n- small") < strings.Index(said, "large") || !strings.Contains(said, "In model.txt: it") {
		t.Fatal(got["ready"], said)
	}
	got = b.review("settle", map[string]any{"scope": scope, "recorded_tips": b.tips, "findings": []any{finding("small", false)}})
	if got["ready"] != true || got["lines"].([]any)[0] != "Review: no blocking finding." {
		t.Fatal(got)
	}
}

// The question shows what a review typically costs and the most it can cost,
// and that the money for it is held back at any limit.
func TestThePlanOfAReview(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	plan := func(usd float64) (map[string]any, string) {
		t.Helper()
		p, err := b.call("plan", map[string]any{"project": "PRJ-app", "max_cost_usd": usd})
		if err != nil {
			t.Fatal(err)
		}
		return p, p["cost"].(string)
	}
	p, cost := plan(10)
	if !strings.Contains(cost, "The review: typically 0.") || !strings.Contains(cost, "at most 3.00; 1.00 USD is held back") || p["review"].(map[string]any)["hold_usd"] != 1.0 {
		t.Fatal(cost)
	}
	// Also at a low limit: the units are what builds less, and the question
	// says when the next run builds the rest.
	p, cost = plan(1.05)
	if !strings.Contains(cost, "1.00 USD is held back") || !strings.Contains(cost, "are built by the next lgs build") || p["review"].(map[string]any)["hold_usd"] != 1.0 {
		t.Fatal(cost)
	}
	// Nothing is started when what is left pays for no turn.
	low, err := b.call("plan", map[string]any{"project": "PRJ-app", "max_cost_usd": 1.04})
	if why, _ := low["why"].(string); err != nil || low["refused"] != "limit" || !strings.Contains(why, "--max-cost that works is 1.05") {
		t.Fatal(low, err)
	}
	// With nothing to build the question is of the review alone, until what is
	// checked out holds the branch.
	b.reviewed(map[string]string{"model.txt": "m\n"}, nil)
	p = b.plan("model")
	cost = p["cost"].(string)
	if p["review_only"] != true || p["stages"] != nil || p["branch"] == nil || !strings.Contains(cost, "The review: typically 0.") ||
		!strings.Contains(p["summary"].(string), "desk: forma/build-1") {
		t.Fatal(p)
	}
	gitIn(t, b.code, "merge", "-q", "--ff-only", "forma/build-1")
	if p = b.plan("model"); p["nothing"] != true {
		t.Fatal(p)
	}
}
