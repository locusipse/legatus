package build

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/folders"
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
		len(yes.Missing.Gaps)+len(yes.Missing.Records)+len(yes.Missing.Specs) != 0 {
		t.Fatalf("%+v %+v", yes, yes.Node)
	}

	no := green("green.json", 1)
	if no.Green || no.Graph != "9865cb80d04fde5dca2c5212b76ce082401dfdf027cb0f48c0ba41f64c881c8e" || no.Node == nil || no.Node.Name != "desk-rules" {
		t.Fatalf("%+v %+v", no, no.Node)
	}
	why := no.NotGreen("desk-rules", "desk")
	for _, want := range []string{`Nothing says what must hold of "desk-rules"`, "open question: which", "spec stale: generated/specs/desk-rules.md"} {
		if !strings.Contains(why, want) {
			t.Errorf("no %q in:\n%s", want, why)
		}
	}
}

// The rehearsal of a build lists, in its own Centurion home, what the build's
// workflows name of the machine: its own stand-in for lgs and its own folder,
// and gives the run those two. So the run is asked for no permission, and what
// is listed is nothing of the person's.
func TestTheRehearsalListsItsOwnFolder(t *testing.T) {
	seen := t.TempDir()
	j := rehearsalIn(t, "#!/bin/sh\n"+
		"cp \"$CENTURION_HOME/config.toml\" '"+seen+"/config.toml'\n"+
		"while [ $# -gt 0 ]; do [ \"$1\" = --input ] && printf %s \"$2\" >'"+seen+"/input'; shift; done\n"+
		"echo '{\"id\":\"r\",\"status\":\"completed\",\"result\":{\"result\":{\"state\":\"waiting\",\"review\":{\"reviewed\":true}}}}'\n")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	if tried := worker(t, j, nil); !tried.OK {
		t.Fatal(tried.Why)
	}
	config, err := os.ReadFile(filepath.Join(seen, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(seen, "input"))
	if err != nil {
		t.Fatal(err)
	}
	var input struct{ Lgs, Work string }
	if err := json.Unmarshal(data, &input); err != nil {
		t.Fatal(err)
	}
	if filepath.Base(input.Lgs) != "lgs" || filepath.Base(input.Work) != "w" || filepath.Dir(input.Lgs) != filepath.Dir(input.Work) {
		t.Fatalf("lgs %q, work %q", input.Lgs, input.Work)
	}
	want := []folders.Grant{}
	for _, w := range [][3]string{{folders.GrantFolder, "folder", input.Work}, {folders.GrantProgram, "program", input.Lgs}} {
		want = append(want, folders.Grant{Kind: w[0], Label: "lgs-rehearsal legatus/build " + w[1], Path: w[2],
			Workflow: "legatus/build@10", Digest: "fb42b2fa394e08a94095e08ab1405d8fe86e975b5a82988c84c9b6865c2e67ff", Children: "76501aa8c3f0f203e85fdb561550f30a165b127e53b31b4c702e2b2288eae455"})
	}
	if got := folders.Grants(string(config)); !slices.Equal(got, want) {
		t.Errorf("%+v, not %+v:\n%s", got, want, config)
	}
}
