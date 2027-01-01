package cli

// The commands that a refusal prints, each run as it is printed.

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakehost"
)

var quoted = regexp.MustCompile(`'(lgs [^'\n]+)'`)

// runsAsPrinted runs a command that was printed, with its placeholders filled in, and
// fails when the program does not know it or an option of it.
func (w *world) runsAsPrinted(dir, command string, fill map[string]string) (int, string) {
	w.t.Helper()
	args := strings.Fields(command)[1:]
	for i, a := range args {
		if v, ok := fill[a]; ok {
			args[i] = v
		}
	}
	c := w.cmd(dir, w.lgs, args...)
	timer := time.AfterFunc(90*time.Second, func() { _ = c.Process.Kill() })
	defer timer.Stop()
	out, _ := c.CombinedOutput()
	code := c.ProcessState.ExitCode()
	for _, no := range []string{"flag provided but not defined", "unknown command", "usage:", "Usage of"} {
		if strings.Contains(string(out), no) {
			w.t.Errorf("%q does not run:\n%s", command, out)
		}
	}
	return code, string(out)
}

// A design with no part, then one with gaps and a stale spec: what lgs and
// forma say of it names commands, and each of them runs.
func TestWhatARefusedBuildPrintsRuns(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	folder, repo := w.shelf(part{name: "model"})
	w.node(folder, partID(1), "library", "lamp", deskSystem, map[string]any{"intent": "It is a lamp."})
	w.node(folder, partID(0), "library", "model", deskSystem, map[string]any{"intent": "It is another model.",
		"pattern": map[string]any{"name": "plain", "version": "1"}, "exposes": []any{map[string]any{"names": []string{"model"}}},
		"invariants": []string{"`test -f shelf.model.txt` succeeds"}})
	w.forma(folder, "fmt", folder)
	w.commit(folder, "a part with nothing that must hold, and a spec that is old")
	out, err := w.lgsIn(repo, "build").CombinedOutput()
	if err == nil {
		t.Fatal("built:", string(out))
	}
	said := string(out)
	holds(t, said, "is not green", "lamp", "shelf.model", "lgs forma <command> "+folder, "/forma:gap-check")
	if strings.Contains(said, "--project desk <file>") {
		t.Error(said)
	}
	// Forma's own command for the spec, run the way the sentence says.
	named := regexp.MustCompile(`\(forma (spec[^)]*)\)`).FindStringSubmatch(said)
	if named == nil {
		t.Fatal("no command for the spec:\n" + said)
	}
	if code, out := w.runsAsPrinted(repo, "lgs forma "+named[1]+" "+folder, nil); code != 0 {
		t.Fatal(code, out)
	}
	again, _ := w.lgsIn(repo, "build").CombinedOutput()
	if strings.Contains(string(again), "spec stale") || strings.Contains(string(again), "spec missing") {
		t.Errorf("the specs were not written:\n%s", again)
	}
}

// A design with no part: each command the refusal names runs.
func TestWhatADesignWithNoPartPrintsRuns(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	repo := filepath.Join(w.root, "desk")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	w.run(repo, "git", "init", "-q")
	w.run(repo, "git", "commit", "-q", "--allow-empty", "-m", "start")
	w.forma(repo, "project", "new", "--name", "desk")
	out, _ := w.lgsIn(repo, "build").CombinedOutput()
	folder := filepath.Join(w.root, ".legatus", "forma", "projects", "desk")
	w.write("wanted.md", "- a lending desk\n")
	fill := map[string]string{"<file>": filepath.Join(w.root, "wanted.md")}
	commands := quoted.FindAllStringSubmatch(string(out), -1)
	var ran []string
	for _, c := range commands {
		code, said := w.runsAsPrinted(repo, c[1], fill)
		ran = append(ran, c[1])
		if strings.Contains(c[1], " drop ") && code != 0 {
			t.Error(c[1], code, said)
		}
	}
	for _, want := range []string{"lgs forma intake --project desk", "lgs forma drop --commit " + folder + " <file>"} {
		if !slices.Contains(ran, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}
