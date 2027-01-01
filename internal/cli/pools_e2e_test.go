//go:build darwin || linux

package cli

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/faketerm"
	"github.com/locusipse/legatus/internal/profile"
)

// system makes a project and its repository, both of name, with a unit for
// each command: independent ones, whose one eval is that the command succeeds.
func (w *world) system(name string, commands map[string]string) (folder, repo string) {
	w.t.Helper()
	repo = filepath.Join(w.root, name)
	if err := os.Mkdir(repo, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.run(repo, "git", "init", "-q")
	w.run(repo, "git", "commit", "-q", "--allow-empty", "-m", "start")
	w.forma(repo, "project", "new", "--name", name)
	folder = filepath.Join(w.root, ".legatus", "forma", "projects", name)
	products, _ := filepath.Glob(filepath.Join(folder, "graph", "PROD-*"))
	if len(products) != 1 {
		w.t.Fatal("no product in", folder)
	}
	w.node(folder, deskSystem, "system", "shelf", filepath.Base(products[0]),
		map[string]any{"intent": "It is a shelf.", "invariants": []string{"A book is never lost."}})
	at := 0
	for _, unit := range slices.Sorted(maps.Keys(commands)) {
		w.node(folder, partID(at), "library", unit, deskSystem, map[string]any{"intent": "It is " + unit + ".",
			"pattern": map[string]any{"name": "plain", "version": "1"}, "exposes": []any{map[string]any{"names": []string{unit}}},
			"invariants": []string{"`" + commands[unit] + "` succeeds"}})
		at++
	}
	w.commitDesign(folder)
	w.allowed("sh")
	return folder, repo
}

// keep approves a profile of the repository name whose one command is argv.
func (w *world) keep(folder, repo, name string, heavy bool, argv ...string) {
	w.t.Helper()
	if err := profile.Keep(folder, profile.Entry{Repository: name, Branch: "main", Commit: w.head(repo),
		Commands: []profile.Command{{Argv: argv, Heavy: heavy, TimeoutSeconds: profile.MostSeconds}}}); err != nil {
		w.t.Fatal(err)
	}
}

// Two projects build at once while a command outside any run holds the one slot
// of heavy work: the light project is not held up, the heavy one says what it
// waits for and runs nothing, and then runs its commands one after the other. A
// command of a heavy step that asks for a slot itself does not wait.
func TestHeavyCommandsOfBuildsWaitTheirTurn(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	log := filepath.Join(w.root, "log")
	// What runs between "in" and "out" holds the slot.
	w.write("heavy.sh", "echo in $1 >>'"+log+"'; sleep 3; echo out $1 >>'"+log+"'; test -f shelf.$1.txt\n")
	w.write("nest.sh", "'"+os.Getenv("LGS_E2E_CENTURION")+"' pool run -- true && test -f shelf.$1.txt\n")
	w.write("light.sh", "test -f shelf.$1.txt\n")
	at := func(name string) string { return filepath.Join(w.root, name) }
	heavy, heavyRepo := w.system("desk", map[string]string{
		"one": "sh " + at("heavy.sh") + " one", "two": "sh " + at("heavy.sh") + " two", "nest": "sh " + at("nest.sh") + " nest"})
	w.keep(heavy, heavyRepo, "desk", true, "sh")
	light, lightRepo := w.system("case", map[string]string{"lid": "sh " + at("light.sh") + " lid"})
	w.keep(light, lightRepo, "case", false, "sh")

	// Work of another's, which holds the slot until it is told to end.
	outside := w.cmd(w.root, w.lgs, "centurion", "pool", "run", "--", "sh", "-c",
		"echo x >'"+at("holding")+"'; while [ ! -e '"+at("release")+"' ]; do sleep 0.2; done")
	if err := outside.Start(); err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			w.write("release", "")
			if err := outside.Wait(); err != nil {
				t.Error("pool run:", err)
			}
		}
	}
	t.Cleanup(release)
	for end := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(at("holding")); err == nil {
			break
		} else if time.Now().After(end) {
			t.Fatal("pool run got no slot")
		}
	}

	first := w.begin(heavyRepo)
	approve(first)
	first.Wait("waiting for a slot of the pool heavy, held by the command")
	second := w.begin(lightRepo)
	approve(second)
	finished(t, second, "Built: shelf.lid")
	if said, _ := os.ReadFile(log); len(said) != 0 {
		t.Fatalf("a heavy command ran while the slot was held:\n%s", said)
	}
	if list := w.run(w.root, w.lgs, "centurion", "pool", "list"); !strings.Contains(list, "heavy") {
		t.Error("pool list:", list)
	}
	release()
	finished(t, first, "Built: ")
	says(t, first, "shelf.one", "shelf.two", "shelf.nest", "Evals: 3 pass, 0 fail")
	said, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	// One after the other: each "in" is followed by its own "out".
	lines := strings.Split(strings.TrimSpace(string(said)), "\n")
	for i := 0; i < len(lines); i += 2 {
		if i+1 >= len(lines) || lines[i+1] != "out "+strings.TrimPrefix(lines[i], "in ") {
			t.Fatalf("heavy commands ran side by side:\n%s", said)
		}
	}
	if len(lines) < 4 {
		t.Fatalf("too few runs:\n%s", said)
	}
	t.Logf("heavy runs:\n%s", said)
}

// What drafting a profile costs comes out of the limit of the build, and a
// limit too small for both is refused before a model is called.
func TestDraftingAProfileIsPaidFromTheBuildsLimit(t *testing.T) {
	w := newInstall(t, fakehost.Replies{BuildUSD: 0.5, Assess: map[string][]fakehost.Assess{"desk": {{
		Commands: []map[string]any{{"argv": []string{"test"}, "heavy": false, "timeout_seconds": 60}}, Why: "A stand-in."}}}})
	folder, repo := w.shelf(part{name: "model"})
	if err := os.Remove(profile.Path(folder)); err != nil {
		t.Fatal(err)
	}
	out, err := w.lgsIn(repo, "build", "--max-cost", "1.07").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "is too small") || !strings.Contains(string(out), "the least that works is 1.10") {
		t.Fatal(err, string(out))
	}
	if asked, err := fakehost.Budgets(w.root); err != nil || len(asked) != 0 {
		t.Fatal("a model was called:", asked, err)
	}
	term := faketerm.Start(t, w.lgsIn(repo, "build", "--max-cost", "3"))
	term.Wait("taken from the limit of $3.00")
	term.Wait("test: light, at most 1m0s")
	approve(term)
	term.Wait("drafting cost $0.50 of the limit of $3.00: $2.50 is left")
	term.Wait("Approve to start")
	says(t, term, "Drafting the profile cost 0.50 USD of the limit of 3.00", "at most 2.50 USD")
	approve(term)
	finished(t, term, "of at most 2.50")
}
