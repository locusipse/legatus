package links

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// owe leaves what an older lgs left when it was killed before the specs.
func owe(t Tools, p Project) error {
	file := t.owedFile(p.ID)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(file, []byte("{}"), 0o600)
}

// specWriter is a project folder with git and one spec, a forma that writes
// that spec from the graph, and specs that are owed.
func specWriter(t *testing.T) (Tools, Project, func(args ...string) string, func(name, text string)) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "t")
		t.Setenv("GIT_"+who+"_EMAIL", "t@example.invalid")
	}
	root := t.TempDir()
	p := Project{ID: "P-1", Name: "desk", Folder: filepath.Join(root, "desk")}
	write := func(name, text string) {
		t.Helper()
		file := filepath.Join(p.Folder, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", p.Folder}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	write("graph/a", "new\n")
	write("generated/specs/a.md", "old\n")
	write("generated/specs/gone.md", "gone\n")
	write("generated/specs/b.md", "b\n")
	git("init", "-q")
	git("add", "--all")
	git("commit", "-q", "-m", "start")
	forma := filepath.Join(root, "forma")
	if err := os.WriteFile(forma, []byte(`#!/bin/sh
case "$1 $2" in
'project list') echo '[{"id":"P-1","name":"desk","folder":"`+p.Folder+`"}]' ;;
spec*) cp "$2/graph/a" "$2/generated/specs/a.md"; cp "$2/graph/a" "$2/generated/specs/added.md"; rm -f "$2/generated/specs/gone.md" ;;
esac
`), 0o755); err != nil {
		t.Fatal(err)
	}
	tools := Tools{Forma: forma, Home: filepath.Join(root, "home")}
	if err := owe(tools, p); err != nil {
		t.Fatal(err)
	}
	return tools, p, git, write
}

// Specs that are owed are written from what is committed, and only they are
// committed, whatever else is in the folder.
func TestOwedSpecsAreOfTheCommit(t *testing.T) {
	tools, p, git, write := specWriter(t)
	write("graph/a", "a person's draft\n")
	write("graph/mine", "mine\n")
	write("generated/mine.txt", "mine\n")
	write("generated/specs/b.md", "my edit\n")
	git("add", "graph/mine")
	// A write that was cut short: one file is there, and one is taken off.
	write("generated/specs/a.md", "new\n")
	if err := os.Remove(filepath.Join(p.Folder, "generated/specs/gone.md")); err != nil {
		t.Fatal(err)
	}
	if committed, err := tools.writeOwed(context.Background(), p.ID); err != nil || !committed {
		t.Fatal(committed, err)
	}
	if got := git("show", "--name-status", "--no-renames", "--format=", "HEAD"); got != "M\tgenerated/specs/a.md\nA\tgenerated/specs/added.md\nD\tgenerated/specs/gone.md" {
		t.Error(got)
	}
	if got := git("show", "HEAD:generated/specs/added.md"); got != "new" {
		t.Error(got)
	}
	if got := git("status", "--porcelain", "--untracked-files=all"); got != "M generated/specs/b.md\n M graph/a\nA  graph/mine\n?? generated/mine.txt" {
		t.Errorf("%q", got)
	}
	if committed, err := tools.writeOwed(context.Background(), p.ID); committed || err != nil {
		t.Error("written twice:", committed, err)
	}
}

// A person's change of one of the files stops it, and nothing is lost.
func TestOwedSpecsStopAtAPersonsChange(t *testing.T) {
	for how, change := range map[string]func(write func(string, string), git func(...string) string){
		"an edit": func(write func(string, string), _ func(...string) string) { write("generated/specs/a.md", "my edit\n") },
		"a staged edit": func(write func(string, string), git func(...string) string) {
			write("generated/specs/a.md", "my edit\n")
			git("add", "--all")
		},
		"a file of mine": func(write func(string, string), _ func(...string) string) {
			write("generated/specs/added.md", "mine\n")
		},
	} {
		t.Run(how, func(t *testing.T) {
			tools, p, git, write := specWriter(t)
			change(write, git)
			head, before := git("rev-parse", "HEAD"), git("status", "--porcelain", "--untracked-files=all")
			committed, err := tools.writeOwed(context.Background(), p.ID)
			if committed || err == nil || !strings.Contains(err.Error(), "commit or restore it") || !strings.Contains(err.Error(), "generated/specs/a") {
				t.Fatal(committed, err)
			}
			if git("rev-parse", "HEAD") != head || git("status", "--porcelain", "--untracked-files=all") != before {
				t.Error("something was changed:", git("status", "--porcelain"))
			}
			git("add", "--all")
			git("commit", "-q", "-m", "mine")
			// Committed, it is forma's to write again.
			if committed, err := tools.writeOwed(context.Background(), p.ID); err != nil || !committed {
				t.Error(committed, err)
			}
		})
	}
}
