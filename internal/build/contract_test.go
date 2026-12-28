package build

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The files of testdata/contract are the same in forma's repository, where a
// test reads the message and writes the answers of `forma units` and `forma
// green`. Here the message is written and the answers read.

func TestTheCommitMessageOfTheContract(t *testing.T) {
	want, err := os.ReadFile("../../testdata/contract/commit.txt")
	if err != nil {
		t.Fatal(err)
	}
	u := &Unit{Unit: "search", ID: "LIB-01a27f54-e1bd-7800-a951-000000000002",
		Key: "5e7207d565c2a99bc0fb532967926d2baa793d9e0ee6301bfd82ec7a6c675c10"}
	results := []Result{{ID: u.ID + ":invariant:1", Status: StatusPass}, {ID: u.ID + ":budget:1", Status: StatusSkip}}
	got := Message(u, results, "2e31cd79d191d5b722051be7ed1b00aeac2a159b",
		[]string{"search/find.go", `model/a "quoted" name.go`, "search/find.go"},
		[]string{`find returns "nothing" for an empty shelf`})
	if got != string(want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestTheAnswerOfUnitsOfTheContract(t *testing.T) {
	data, err := os.ReadFile("../../testdata/contract/units.json")
	if err != nil {
		t.Fatal(err)
	}
	a, err := parseAnswer(data)
	if err != nil {
		t.Fatal(err)
	}
	var names, states []string
	for _, u := range a.Units {
		names = append(names, u.Unit)
		states = append(states, u.Built.State)
		if u.ID == "" || u.Key == "" || u.Repository == "" {
			t.Errorf("%+v", u)
		}
		for _, e := range u.Evals {
			if e.ID == "" || !slices.Contains([]string{ByCommand, ByJudge, NotRun}, e.Method) {
				t.Errorf("%s: %+v", u.Unit, e)
			}
		}
	}
	if !slices.Equal(names, []string{"model", "shelf", "search", "loans"}) || !slices.Equal(states, []string{"never", "unknown", "built", "never"}) {
		t.Fatal(names, states)
	}
	if a.Graph == "" || a.Project.ID == "" || len(a.Repositories) != 2 || a.Repositories[0].Problem != "" || a.Repositories[1].Problem == "" || a.Repositories[0].Last != 1 ||
		a.Repositories[0].From != "forma/build-1" || a.Results == nil || a.Results.Runner != "a builder" {
		t.Fatalf("%+v %+v", a, a.Results)
	}
}

func TestTheAnswerOfGreenOfTheContract(t *testing.T) {
	// forma green exits 1 with its answer when the node is not green.
	green := func(file string, exit int) Green {
		t.Helper()
		kept, err := filepath.Abs("../../testdata/contract/" + file)
		if err != nil {
			t.Fatal(err)
		}
		forma := filepath.Join(t.TempDir(), "forma")
		if err := os.WriteFile(forma, fmt.Appendf(nil, "#!/bin/sh\ncat '%s'\nexit %d\n", kept, exit), 0o755); err != nil {
			t.Fatal(err)
		}
		g, err := Tools{Forma: forma}.Green(context.Background(), "/project", "node")
		if err != nil {
			t.Fatal(err)
		}
		return g
	}

	yes := green("green-yes.json", 0)
	if !yes.Green || yes.Graph != "fa31477c9bccf6ab96aa44c62330405d842952abc9309b6f9b910e85d95b438c" ||
		yes.Node == nil || *yes.Node != (Node{ID: "DM-01a27f54-e1bd-77ff-b96b-000000000001", Name: "model", Kind: "data-model"}) ||
		len(yes.Lacking()) != 0 {
		t.Fatalf("%+v %+v", yes, yes.Node)
	}

	no := green("green.json", 1)
	if no.Green || no.Graph != "65488907720a1291f505fd8cb546ad1df0a6db3b16d4e0c7bee55783444ed380" || no.Node == nil || no.Node.Name != "desk-rules" {
		t.Fatalf("%+v %+v", no, no.Node)
	}
	want := []string{
		`gap: LIB-01a27f54-f150-72cd-a144-000000000009/node.json:1: "desk-rules" has no accept, invariant, budget or promise [no-evals]`,
		"open question: which",
		"spec stale: generated/specs/desk-rules.md (forma spec)",
	}
	if got := no.Lacking(); !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}
