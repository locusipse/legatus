package build

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Each thing that keeps a design from being built is said in words, with a
// command that is an lgs user's.
func TestWhatIsOpenSaysWhatHelps(t *testing.T) {
	var g Green
	if err := json.Unmarshal([]byte(`{"missing":{
		"errors":["graph/x: broken"],
		"gaps":[
			{"file":"CLI-1/node.json","line":1,"code":"no-evals","message":"\"todo.cli\" has no accept, invariant, budget or promise"},
			{"file":"CLI-1/node.json","line":1,"code":"no-pattern","message":"\"todo.cli\" follows no pattern"},
			{"file":"LIB-2/node.json","line":3,"code":"other","message":"\"todo.store\" is odd"}],
		"records":[{"id":"Q-1","name":"where-is-it-kept","kind":"question"}],
		"specs":[{"path":"generated/specs/todo.cli.md","state":"missing"}]}}`), &g); err != nil {
		t.Fatal(err)
	}
	g.Folder = "/my projects/todo"
	why := g.NotGreen("", "todo")
	for _, want := range []string{
		`the project "todo" is not green, so nothing is built`,
		`Nothing says what must hold of "todo.cli"`,
		"lgs forma drop --commit --project todo <file>",
		"lgs forma intake --project todo",
		`"todo.cli" follows no pattern`,
		`add "pattern": "<name>" to '/my projects/todo/graph/CLI-1/node.json'`,
		"lgs forma fmt '/my projects/todo'",
		"LIB-2/node.json:3: \"todo.store\" is odd [other]",
		"/forma:gap-check",
		"graph/x: broken",
		"lgs forma lint '/my projects/todo'",
		"open question: where-is-it-kept",
		"lgs forma queue --project todo",
		"spec missing: generated/specs/todo.cli.md",
		"lgs forma spec '/my projects/todo'",
	} {
		if !strings.Contains(why, want) {
			t.Errorf("no %q in:\n%s", want, why)
		}
	}
	if strings.Contains(why, "'forma") || strings.Contains(why, "Run 'forma") {
		t.Errorf("a command an lgs user does not have:\n%s", why)
	}
}

// An eval that no build runs is named by its node and its words.
func TestAnEvalOfNoUnitIsNamedByItsWords(t *testing.T) {
	forma := filepath.Join(t.TempDir(), "forma")
	answer := `{"node":{"id":"SYS-1","name":"todo"},"evals":[{"id":"SYS-1:invariant:1","text":"Tasks never leave the machine."}]}`
	if err := os.WriteFile(forma, []byte("#!/bin/sh\n[ \"$1 $3 $4\" = \"query evals SYS-1\" ] && echo '"+answer+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := Tools{Forma: forma}.unowned(t.Context(), "/p", []string{"SYS-1:invariant:1", "contract:DM-2"})
	if want := []string{"todo: Tasks never leave the machine.", "contract:DM-2"}; !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}
