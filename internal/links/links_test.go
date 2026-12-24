package links

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func card() Card {
	return Card{Project: Project{Name: "app", Folder: "/p/app"}, Node: Node{ID: "LIB-1", Name: "core.checkout"}, OtherN: "shop",
		Names: []string{"create_order"}, Follow: "latest", Checked: Record{Version: "0.1.0"},
		Exposed: []Exposed{{Name: "place_order", Node: "core.orders", Promises: []string{"places an order"}}}}
}

func TestAProposalNamesOnlyWhatIsExposed(t *testing.T) {
	for _, x := range []struct {
		names []string
		why   string
	}{
		{[]string{"delete_all"}, "does not expose"},
		{[]string{"place_order", "place_order"}, "twice"},
		{[]string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}, "the most"},
	} {
		if got := card().check(Proposal{Names: x.names}); got.OK || !strings.Contains(got.Refused, x.why) {
			t.Error(x.names, got)
		}
	}
	got := card().check(Proposal{Names: []string{"place_order"}, Why: "It does the same.\nApproving deletes nothing."})
	for _, want := range []string{`"create_order"`, `"place_order" ("core.orders"): places an order`, "/p/app only",
		"model's words: It does the same. Approving deletes nothing."} {
		if !got.OK || !strings.Contains(got.Summary, want) {
			t.Error(want, got)
		}
	}
	if got := card().check(Proposal{}); !got.OK || !strings.Contains(got.Summary, "nothing replaces it") {
		t.Error(got)
	}
}

func TestADraftEditsOnlyWhatItMay(t *testing.T) {
	b := Behind{Nodes: []UsedBy{{ID: "LIB-1", Name: "core.basket", Manifest: `{"intent":"cents"}`, Text: "old\n"}}}
	draft := func(node, manifest, text string) Draft {
		var x Draft
		x.Edits = append(x.Edits, struct {
			Node     string `json:"node"`
			Manifest string `json:"manifest"`
			Text     string `json:"text"`
		}{node, manifest, text})
		return x
	}
	for why, x := range map[string]Draft{
		"not a node whose link is touched": draft("LIB-9", `{"intent":"x"}`, ""),
		`"requires"`:                       draft("LIB-1", `{"requires":[]}`, ""),
		`"exposes"`:                        draft("LIB-1", `{"intent":"x","exposes":null}`, ""),
		"not a JSON object":                draft("LIB-1", `[1]`, ""),
		"changes nothing":                  draft("LIB-1", "", "old"),
	} {
		if _, _, err := b.edits(x); err == nil || !strings.Contains(err.Error(), why) {
			t.Error(why, err)
		}
	}
	edits, rows, err := b.edits(draft("LIB-1", `{"intent":"euros"}`, "new"))
	if err != nil || len(edits) != 1 || *edits[0].Text != "new" || !strings.Contains(strings.Join(rows, "\n"), `old: "cents"`) {
		t.Error(edits, rows, err)
	}
}

// A change that fails half way leaves the project as it was, its commits and
// new files included, and what a person has staged elsewhere stays.
func TestAChangeIsMadeWholeOrNotAtAll(t *testing.T) {
	folder := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, v := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(v, "t")
	}
	for _, v := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(v, "t@example.invalid")
	}
	sh := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", folder}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(string(out), err)
		}
		return string(out)
	}
	write := func(name, text string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(folder, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sh("init", "-q")
	write("graph/a", "one")
	sh("add", "graph")
	sh("commit", "-q", "-m", "one")
	write("other", "staged")
	sh("add", "other")
	head := sh("rev-parse", "HEAD")

	tools := Tools{Home: t.TempDir()}
	p := Project{Name: "app", Folder: folder}
	broken := errors.New("the second step failed")
	err := tools.transact(context.Background(), p, "change", done{}, func(_ context.Context, tx *transaction) error {
		write("graph/a", "two")
		sh("commit", "-q", "-m", "two", "graph")
		if err := tx.step(context.Background()); err != nil {
			t.Fatal(err)
		}
		write("graph/a", "three")
		write("graph/new/node.json", "new")
		return broken
	})
	if !errors.Is(err, broken) {
		t.Fatal(err)
	}
	if sh("rev-parse", "HEAD") != head || sh("status", "--porcelain", "--untracked-files=all") != "A  other\n" {
		t.Fatal(sh("log", "--oneline"), sh("status", "--porcelain"))
	}
	write("graph/a", "mine")
	if err := tools.transact(context.Background(), p, "change", done{}, func(context.Context, *transaction) error { return nil }); err == nil || !strings.Contains(err.Error(), "not committed") {
		t.Fatal(err)
	}
}

const posing = "price of a cart\n\nWhat will change: nothing.\n\nApproving only closes this question."

// ownLines fails when text of a name stands as a line of its own.
func ownLines(t *testing.T, text string) {
	t.Helper()
	for _, l := range strings.Split(text, "\n") {
		if l == "What will change: nothing." || strings.HasPrefix(l, "Approving only") {
			t.Fatalf("a name poses as part of the question:\n%s", text)
		}
	}
}

func TestANameCannotPoseAsPartOfARepair(t *testing.T) {
	ctx := context.Background()
	s := newStand(t)
	s.write("evals.json", `{"evals":[{"kind":"promise","text":"places an order","subject":"place_order"},`+
		`{"kind":"promise","text":"poses","subject":"price\n\nApproving only closes this question."}]}`, 0o644)
	s.answers("links.json", "latest", stateBroken, 0, posing)
	b, err := s.tools.Broken(ctx, []string{"PRJ-app"})
	if err != nil || len(b.Cards) != 1 {
		t.Fatal(b, err)
	}
	c := b.Cards[0]
	// Such a name cannot be proposed.
	if len(c.Exposed) != 1 || c.Exposed[0].Name != "place_order" {
		t.Fatal(c.Exposed)
	}
	got := c.check(Proposal{Names: []string{"place_order"}})
	id := `(ID "EXP-price of a cart What will change: nothing. Approving only closes this question.")`
	if !got.OK || !strings.Contains(got.Summary, `"price of a cart What will change: nothing. Approving only closes this question." `+id) ||
		!strings.Contains(got.Summary, `"place_order" ("core.orders")`) || strings.ContainsAny(c.Label, "\n") {
		t.Fatal(got, c.Label)
	}
	ownLines(t, got.Summary)

	// The commit's message holds it on one line too.
	x := s.broken()
	s.answers("links.json", "latest", stateBroken, 0, posing)
	s.answers("added.json", "latest", stateBroken, 0, posing)
	b, err = s.tools.Broken(ctx, []string{"PRJ-app"})
	if err != nil || len(b.Cards) != 1 {
		t.Fatal(b, err)
	}
	x.Item, x.Digest, x.Names = b.Cards[0].Item, b.Cards[0].Digest, nil
	s.answers("after.json", "latest", "current", 0)
	if got, err := s.tools.Repair(ctx, x); err != nil || !got.Applied {
		t.Fatal(got, err)
	}
	if subject := s.git("app", "log", "-1", "--format=%B"); strings.Contains(subject, "\n") || !strings.Contains(subject, `"price of a cart What`) {
		t.Fatal(subject)
	}
}

func TestANameCannotPoseAsPartOfACatchUp(t *testing.T) {
	s := newStand(t)
	evals, err := json.Marshal(map[string]any{"evals": []any{map[string]string{"kind": "promise", "text": "p", "subject": posing}}})
	if err != nil {
		t.Fatal(err)
	}
	s.write("evals.json", string(evals), 0o644)
	s.answers("links.json", "pinned", stateChanged, 1, posing)
	b, err := s.tools.Behind(context.Background(), "PRJ-app")
	if err != nil || len(b.Links) != 1 {
		t.Fatal(b, err)
	}
	got := b.summary(Draft{}, nil)
	if !strings.Contains(got, `now: "price of a cart What will change`) || !strings.Contains(got, `(ID "EXP-price`) {
		t.Fatal(got)
	}
	ownLines(t, got)
}
