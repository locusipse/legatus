//go:build darwin || linux

package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/faketerm"
)

const (
	deskSystem = "SYS-00000000-0000-7000-8000-000000000041"
	deskModel  = "DM-00000000-0000-7000-8000-000000000042"
	deskSearch = "LIB-00000000-0000-7000-8000-000000000043"
	deskLoans  = "SVC-00000000-0000-7000-8000-000000000044"
)

// desk makes a project of one repository whose system "shelf" has three
// units, one requiring the next, with their specs, and returns its folder and
// the repository.
func (w *world) desk() (folder, repo string) {
	w.t.Helper()
	repo = filepath.Join(w.root, "desk")
	if err := os.Mkdir(repo, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.run(repo, "git", "init", "-q")
	w.run(repo, "git", "commit", "-q", "--allow-empty", "-m", "start")
	w.forma(repo, "project", "new", "--name", "desk")
	folder = filepath.Join(w.root, ".legatus", "forma", "projects", "desk")
	products, _ := filepath.Glob(filepath.Join(folder, "graph", "PROD-*"))
	if len(products) != 1 {
		w.t.Fatal("no product in", folder)
	}
	node := func(id, kind, name, parent string, more map[string]any) {
		more["intent"] = "It is " + name + "."
		if kind != "system" {
			more["pattern"] = map[string]any{"name": "plain", "version": "1"}
		}
		w.node(folder, id, kind, name, parent, more)
	}
	requires := func(id, name string) []any {
		return []any{map[string]any{"node": id, "uses": []any{map[string]any{"name": name}}}}
	}
	node(deskSystem, "system", "shelf", filepath.Base(products[0]), map[string]any{"invariants": []string{"A book is never lost."}})
	node(deskModel, "data-model", "model", deskSystem, map[string]any{
		"exposes": []any{map[string]any{"names": []string{"Book"}}}, "invariants": []string{"`test -f shelf.model.txt` succeeds"}})
	node(deskSearch, "library", "search", deskSystem, map[string]any{"requires": requires(deskModel, "Book"),
		"exposes": []any{map[string]any{"names": []string{"find"}}}, "invariants": []string{"Search never writes."}})
	node(deskLoans, "service", "loans", deskSystem, map[string]any{"requires": requires(deskSearch, "find"),
		"invariants": []string{"A loan names one book."}})
	w.forma(folder, "fmt", folder)
	w.forma(folder, "spec", folder)
	w.run(folder, "git", "add", "--all")
	w.run(folder, "git", "commit", "-q", "-m", "the graph")
	return folder, repo
}

// listForma adds Forma's folder to Centurion's configuration, as a person is
// told to by forma.
func (w *world) listForma() {
	w.t.Helper()
	w.forma(w.root, "workflows")
	config := filepath.Join(w.root, ".legatus", "centurion", "config.toml")
	data, err := os.ReadFile(config)
	if err != nil {
		w.t.Fatal(err)
	}
	data = append(data, []byte("\n[workflow_folder.\"forma\"]\npath = \""+filepath.Join(w.root, ".legatus", "forma", "workflows")+"\"\n")...)
	if err := os.WriteFile(config, data, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// killDaemonDuringDryRun kills the daemon of the test's own home as soon as a
// dry run has made its folder.
func (w *world) killDaemonDuringDryRun(tmp string) {
	w.t.Helper()
	lock := filepath.Join(w.root, ".legatus", "centurion", "data", "centurion.db.serve.lock")
	for start := time.Now(); time.Since(start) < time.Minute; time.Sleep(10 * time.Millisecond) {
		if dry, _ := filepath.Glob(filepath.Join(tmp, "lgts-dry-*")); len(dry) == 0 {
			continue
		}
		data, err := os.ReadFile(lock)
		if err != nil {
			w.t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || !strings.Contains(w.run(w.root, "ps", "-o", "command=", "-p", strconv.Itoa(pid)), w.root) {
			w.t.Fatal("not the daemon of this test:", string(data), err)
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			w.t.Fatal(err)
		}
		return
	}
	w.t.Fatal("no dry run started")
}

func TestHandoffWithTheRealPrograms(t *testing.T) {
	// The stand-in's builder writes a file named after its unit.
	w := newInstall(t, fakehost.Replies{})
	w.listForma()
	_, repo := w.desk()
	head := w.head(repo)
	branches := func() string {
		return w.run(repo, "git", "for-each-ref", "--format=%(refname:short)", "refs/heads/forma")
	}
	// The dry runs make their folders here and nowhere else.
	tmp := filepath.Join(w.root, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)

	// A dry run that fails stops the handoff and says which part failed.
	broken := filepath.Join(w.root, "noworkflows")
	if err := os.WriteFile(broken, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	term := faketerm.Start(t, w.lgtsIn(repo, "handoff", "shelf"))
	term.Wait("writing forma's build")
	if code := term.Exit(); code != ExitFailed || !strings.Contains(flat(term.Text()), "dry run of build 1 of 1 failed") {
		t.Fatalf("exit %d\n%s", code, term.Text())
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}

	// A daemon that dies during the dry run: its step is run again.
	term = faketerm.Start(t, w.lgtsIn(repo, "handoff", "shelf"))
	w.killDaemonDuringDryRun(tmp)
	term.Wait("Hand over")
	for range 4 {
		term.Send("\x1b[6~")
	}
	for _, want := range []string{"3 units to build", "Wave 3", "forma/build-1", "Dry run: passed", "An estimate, not a price", "Limit: at most 10.00 USD", "asks once more"} {
		if !strings.Contains(flat(term.Text()), want) {
			t.Errorf("no %q in\n%s", want, term.Text())
		}
	}
	if branches() != "" || w.head(repo) != head {
		t.Fatal("written before the approval: " + branches())
	}
	decide(term, false, "not yet")
	finished(t, term, "you did not begin")
	if turns, err := fakehost.Budgets(w.root); err != nil || len(turns) != 0 || branches() != "" {
		t.Fatal(turns, err, branches())
	}

	term = faketerm.Start(t, w.lgtsIn(repo, "handoff", "shelf"))
	term.Wait("Hand over")
	approve(term)
	term.Wait("Approve to start")
	if branches() != "" {
		t.Fatal("written before forma's gate: " + branches())
	}
	approve(term)
	term.Wait("All that was approved is built")
	if code := term.Exit(); code != ExitOK {
		t.Fatalf("exit %d\n%s", code, term.Text())
	}
	if got := branches(); got != "forma/build-1\n" {
		t.Fatal(got)
	}
	log := w.run(repo, "git", "log", "--format=%s", "forma/build-1")
	for _, unit := range []string{"Build: shelf.model", "Build: shelf.search", "Build: shelf.loans"} {
		if !strings.Contains(log, unit) {
			t.Error("no", unit, "in", log)
		}
	}
	if w.head(repo) != head {
		t.Error("the checkout moved")
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, "lgts-dry-*")); len(left) != 0 {
		t.Error("a dry run left its folder:", left)
	}

	// Again: nothing to build, and no run.
	out, err := w.lgtsIn(repo, "handoff", "shelf").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "there is nothing to build") {
		t.Fatal(err, string(out))
	}
}
