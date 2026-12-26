package build

import (
	"os"
	"slices"
	"testing"
)

// The files of testdata/contract are the same in forma's repository, where a
// test reads the message and writes the answer of `forma units`. Here the
// message is written and the answer read.

func TestTheCommitMessageOfTheContract(t *testing.T) {
	want, err := os.ReadFile("../../testdata/contract/commit.txt")
	if err != nil {
		t.Fatal(err)
	}
	u := &Unit{Unit: "search", ID: "LIB-01a27f54-e1bd-7800-a951-000000000002",
		Key: "5e7207d565c2a99bc0fb532967926d2baa793d9e0ee6301bfd82ec7a6c675c10"}
	results := []Result{{ID: u.ID + ":invariant:1", Status: StatusPass}, {ID: u.ID + ":budget:1", Status: StatusSkip}}
	got := Message(u, results, "2e31cd79d191d5b722051be7ed1b00aeac2a159b",
		[]string{"search/find.go", `model/a "quoted" name.go`, "search/find.go"})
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
