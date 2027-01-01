package build

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// What is not green is told as forma tells it, and then how its commands are
// run through lgs. No command of another tool is spelled in forma's stead.
func TestWhatIsOpenIsSaidByForma(t *testing.T) {
	var g Green
	if err := json.Unmarshal([]byte(`{"missing":{
		"gaps":[{"file":"CLI-1/node.json","line":1,"code":"no-evals","message":"\"todo.cli\" has no accept"}],
		"records":[{"id":"Q-1","name":"where-is-it-kept","kind":"question"}],
		"specs":[{"path":"generated/specs/todo.cli.md","state":"missing"}]}}`), &g); err != nil {
		t.Fatal(err)
	}
	g.Folder, g.Said = "/my projects/todo", []string{"the graph is not green:", "  spec missing: generated/specs/todo.cli.md (forma spec)"}
	why := g.NotGreen("", "todo")
	for _, want := range []string{
		`the project "todo" is not green, so nothing is built. Forma says:`,
		"spec missing: generated/specs/todo.cli.md (forma spec)",
		"'lgs forma <command> '/my projects/todo''",
		"'lgs forma queue --project todo'",
		"open Claude Code in /my projects/todo and run /forma:gap-check",
	} {
		if !strings.Contains(why, want) {
			t.Errorf("no %q in:\n%s", want, why)
		}
	}
	g.Edited = []string{"generated/specs/todo.cli.md"}
	if why := g.NotGreen("", "todo"); !strings.Contains(why, "commit them or put them back") || strings.Contains(why, "<command>") || strings.Contains(why, "forma spec") {
		t.Error(why)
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
	// One that says much is cut, so that the question reaches its cost.
	long := strings.Replace(answer, "leave the machine", strings.Repeat("and more ", 30), 1)
	if err := os.WriteFile(forma, []byte("#!/bin/sh\necho '"+long+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got = Tools{Forma: forma}.unowned(t.Context(), "/p", []string{"SYS-1:invariant:1"})
	if len(got) != 1 || len(got[0]) > 120+len(" [cut]") || !strings.HasPrefix(got[0], "todo: Tasks never and more") {
		t.Fatalf("%q", got)
	}
}
