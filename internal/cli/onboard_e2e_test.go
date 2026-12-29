//go:build darwin || linux

package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/faketerm"
)

// The folder of repositories of these tests: shop-api needs billing by its
// go.mod, shop-migrations is released with shop-api, and notes has nothing to
// do with any of them.
var folderRepositories = map[string]map[string]string{
	"billing":         {"go.mod": "module example.com/billing\n", "README.md": "Prices and invoices. Released on its own.\n"},
	"notes":           {"notes.py": "print('recipes')\n", "README.md": "My recipes.\n"},
	"shop-api":        {"go.mod": "module example.com/shop-api\n\nrequire example.com/billing v1.0.0\n", "README.md": "Released with shop-migrations.\n"},
	"shop-migrations": {"001.sql": "create table orders(id int);\n", "README.md": "Applied by a release of shop-api.\n"},
	"web":             {"package.json": `{"name":"web"}` + "\n", "README.md": "The site. Released on its own.\n"},
}

// groupings are what the stand-in proposes: all of them as one project, and
// after that the four there are.
func groupings() fakehost.Replies {
	group := func(projects ...string) fakehost.Onboard {
		return fakehost.Onboard{Reply: []byte(`{"projects":[` + strings.Join(projects, ",") + `],"requires":[]}`)}
	}
	one := func(name string, repos ...string) string {
		list, _ := json.Marshal(repos)
		return `{"name":"` + name + `","existing":false,"repositories":` + string(list) + `,"why":"released as one"}`
	}
	return fakehost.Replies{Onboard: map[string][]fakehost.Onboard{"billing": {
		group(one("everything", "billing", "notes", "shop-api", "shop-migrations", "web")),
		group(one("billing", "billing"), one("notes", "notes"), one("shop", "shop-api", "shop-migrations"), one("web", "web")),
	}}}
}

// folder makes the repositories and returns the folder that holds them.
func (w *world) folder() string {
	w.t.Helper()
	folder := filepath.Join(w.root, "work")
	for name, files := range folderRepositories {
		dir := filepath.Join(folder, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			w.t.Fatal(err)
		}
		for file, text := range files {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o644); err != nil {
				w.t.Fatal(err)
			}
		}
		w.run(dir, "git", "init", "-q")
		w.run(dir, "git", "add", "--all")
		w.run(dir, "git", "commit", "-q", "-m", "start")
	}
	return folder
}

// state is everything of the repositories that could have been written.
func (w *world) state(folder string) []string {
	w.t.Helper()
	var out []string
	err := filepath.Walk(folder, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		line := p + " " + info.Mode().String()
		if !info.IsDir() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			line += " " + strconv.Quote(string(data))
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

type project struct {
	ID, Name, Folder string
	Repositories     []struct{ Name, Path string }
}

// projects are forma's, by name, and each is in planar's registry.
func (w *world) projects() map[string]project {
	w.t.Helper()
	var list []project
	out := w.forma(w.root, "project", "list", "--json")
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		w.t.Fatal(err, out)
	}
	registry := w.run(w.root, w.lgs, "planar", "project", "list", "--json")
	all := map[string]project{}
	for _, p := range list {
		if _, twice := all[p.Name]; twice || !strings.Contains(registry, p.ID) {
			w.t.Fatal("twice, or not registered:", p.Name, registry)
		}
		all[p.Name] = p
	}
	return all
}

// lgsIn is a run of lgs in dir.
func (w *world) lgsIn(dir string, args ...string) *exec.Cmd {
	return w.cmd(dir, w.lgs, args...)
}

// approve reads the question on the screen to its end and approves it.
func approve(term *faketerm.Terminal) {
	for range 4 {
		term.Send("\x1b[6~") // a page down
	}
	decide(term, true, "")
}

// answer types the answer of a question of free text.
func answer(term *faketerm.Terminal, words string) {
	time.Sleep(700 * time.Millisecond)
	term.Send(words)
	term.Send("\r")
}

func (w *world) made() {
	w.t.Helper()
	all := w.projects()
	var names []string
	for name, p := range all {
		var repos []string
		for _, r := range p.Repositories {
			repos = append(repos, r.Name)
		}
		slices.Sort(repos)
		names = append(names, name+"="+strings.Join(repos, "+"))
	}
	slices.Sort(names)
	want := []string{"billing=billing", "notes=notes", "shop=shop-api+shop-migrations", "web=web"}
	if !slices.Equal(names, want) {
		w.t.Fatal(names)
	}
	// A new project is a repository of the person's: their name, and the
	// branch they name new ones.
	for name, p := range all {
		if who := w.run(p.Folder, "git", "log", "--format=%an <%ae> %cn %D", "-1"); !strings.HasPrefix(who, "t <t@example.invalid> t HEAD -> main") {
			w.t.Fatal(name, who)
		}
	}
	// The requirement a file states is kept, committed, in the requiring one.
	shop := all["shop"].Folder
	if log := w.run(shop, "git", "log", "--format=%s"); strings.Count(log, "Record that this project requires billing") != 1 {
		w.t.Fatal(log)
	}
	if status := w.run(shop, "git", "status", "--porcelain"); status != "" {
		w.t.Fatal(status)
	}
}

func TestHereWithTheRealPrograms(t *testing.T) {
	w := newInstall(t, groupings())
	folder := w.folder()
	before := w.state(folder)

	term := faketerm.Start(t, w.lgsIn(folder, ".", "--max-cost", "6"))
	term.Wait("go into 1 projects")
	decide(term, false, "they ship apart")
	term.Wait("go into 4 projects")
	if len(w.projects()) != 0 {
		t.Fatal("made before the approval")
	}
	approve(term)
	term.Wait("Which projects should be extracted")
	if len(w.projects()) != 0 {
		t.Fatal("made before the choice")
	}
	answer(term, "none")
	finished(t, term, "4 projects made.")
	for _, want := range []string{"read from", "shop-api/go.mod", "An estimate, not a price", "Limit: at most 6.00 USD"} {
		if !strings.Contains(flat(term.Text()), want) {
			t.Errorf("no %q in\n%s", want, term.Text())
		}
	}
	w.made()
	if !slices.Equal(w.state(folder), before) {
		t.Fatal("a repository was written")
	}

	// Again: nothing to do, no run and no model.
	turns, err := fakehost.Budgets(w.root)
	if err != nil {
		t.Fatal(err)
	}
	out := w.run(folder, w.lgs, ".")
	again, err := fakehost.Budgets(w.root)
	if err != nil || len(again) != len(turns) || followID.MatchString(out) || !strings.Contains(out, "already in a project; no model is called") {
		t.Fatal(err, turns, again, out)
	}

	// A repository that is new since: only it is proposed, and an existing
	// project gains it as part of the plan.
	admin := filepath.Join(folder, "shop-admin")
	if err := os.Mkdir(admin, 0o755); err != nil {
		t.Fatal(err)
	}
	w.run(admin, "git", "init", "-q")
	w.run(admin, "git", "commit", "-q", "--allow-empty", "-m", "start")
	replies := fakehost.Replies{Onboard: map[string][]fakehost.Onboard{"shop-admin": {{Reply: []byte(
		`{"projects":[{"name":"shop","existing":true,"repositories":["shop-admin"],"why":"released with the shop"}],"requires":[]}`)}}}}
	w.setenv("CENTURION_CLAUDE", fakehost.Script(t, w.root, replies))
	// The daemon that runs has the old host.
	w.killDaemon()
	term = faketerm.Start(t, w.lgsIn(folder, "."))
	term.Wait("go into 1 projects")
	approve(term)
	term.Wait("Which projects should be extracted")
	answer(term, "none")
	finished(t, term, "1 projects made.")
	if all := w.projects(); len(all) != 4 || len(all["shop"].Repositories) != 3 {
		t.Fatal(all)
	}
}

// Without a terminal the printed commands answer, a second start joins, and
// the commands of the chosen extractions are said.
func TestHereWithoutATerminal(t *testing.T) {
	w := newInstall(t, groupings())
	folder := w.folder()
	// The first grouping is skipped: the four are proposed at once.
	replies := groupings()
	replies.Onboard["billing"] = replies.Onboard["billing"][1:]
	w.setenv("CENTURION_CLAUDE", fakehost.Script(t, w.root, replies))

	start := func() (*exec.Cmd, *syncBuffer) {
		var out syncBuffer
		cmd := w.lgsIn(folder, ".")
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		// A failure below leaves no command of this test running.
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		return cmd, &out
	}
	first, one := start()
	one.wait(t, "lgs centurion gate reject ")
	second, two := start()
	two.wait(t, "already under way")
	two.wait(t, "lgs centurion gate reject ")
	gate := regexp.MustCompile(`lgs centurion gate approve (\S+)`).FindStringSubmatch(one.String())[1]
	w.run(folder, w.lgs, "centurion", "gate", "approve", gate)
	one.wait(t, "lgs centurion gate answer ")
	gate = regexp.MustCompile(`lgs centurion gate answer (\S+)`).FindStringSubmatch(one.String())[1]
	w.run(folder, w.lgs, "centurion", "gate", "answer", gate, "billing limit 3")
	for cmd, out := range map[*exec.Cmd]*syncBuffer{first: one, second: two} {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err, out.String())
		}
		text := out.String()
		if !strings.Contains(text, "4 projects made.") || !regexp.MustCompile(`lgs forma extract --max-cost [0-9.]+ PRJ-`).MatchString(text) ||
			strings.Contains(strings.ToLower(text), "workflow") {
			t.Fatal(text)
		}
	}
	w.made()
}

// A step killed while it makes the projects leaves some made: the run says
// so, and 'lgs .' again goes on with no model turn and no duplicate.
func TestHereAfterAStepThatDies(t *testing.T) {
	replies := groupings()
	replies.Onboard["billing"] = replies.Onboard["billing"][1:]
	w := newInstall(t, replies)
	folder := w.folder()
	before := w.state(folder)

	term := faketerm.Start(t, w.lgsIn(folder, "."))
	term.Wait("go into 4 projects")
	approve(term)
	term.Wait("Which projects should be extracted")
	if err := os.WriteFile(filepath.Join(w.root, "slownew"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	answer(term, "none")
	w.killStep(w.applying(term))
	if code := term.Exit(); code != ExitFailed || !strings.Contains(flat(term.Text()), "was cut short") {
		t.Fatalf("exit %d\n%s", code, term.Text())
	}
	turns, err := fakehost.Budgets(w.root)
	if err != nil {
		t.Fatal(err)
	}
	term = faketerm.Start(t, w.lgsIn(folder, "."))
	// The killed step's forma may have made its project by now, or not: what
	// is left is shown again.
	term.Wait("go into")
	approve(term)
	term.Wait("Which projects should be extracted")
	answer(term, "none")
	finished(t, term, "projects made.")
	w.made()
	again, err := fakehost.Budgets(w.root)
	if err != nil || len(again) != len(turns) {
		t.Fatal("a model was called again", err, turns, again)
	}
	if !slices.Equal(w.state(folder), before) {
		t.Fatal("a repository was written")
	}
}

// The chosen extraction is forma's own command, started in the same terminal
// after the projects are made, on the install's Centurion.
func TestHereStartsFormasExtraction(t *testing.T) {
	replies := groupings()
	replies.Onboard["billing"] = replies.Onboard["billing"][1:]
	w := newInstall(t, replies)
	folder := w.folder()
	// Forma asks the person for these lines before its first extraction.
	config := filepath.Join(w.root, ".legatus", "centurion", "config.toml")
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, ("\n[workflow_folder.\"forma\"]\npath = \"" + filepath.Join(w.root, ".legatus", "forma", "workflows") + "\"\n")...)
	if err := os.WriteFile(config, data, 0o600); err != nil {
		t.Fatal(err)
	}

	term := faketerm.Start(t, w.lgsIn(folder, "."))
	term.Wait("go into 4 projects")
	approve(term)
	term.Wait("Which projects should be extracted")
	answer(term, "billing")
	term.Wait("extracting \"billing\"")
	// Forma's workflows are not the install's to list, so their first start
	// asks to be allowed: Forma's home, and the launcher, whose path an update
	// keeps.
	term.Wait("asks to be allowed, on this machine")
	term.Wait("approve")
	for _, path := range []string{filepath.Join(".legatus", "forma"), filepath.Join(".legatus", "bin", "forma")} {
		if said := flat(term.Text()); !strings.Contains(said, filepath.Join(w.root, path)) {
			t.Error("not asked for", path, said)
		}
	}
	approve(term)
	// Forma's own approval, with the share as its limit. It is rejected.
	term.Wait("Approve to start")
	if !strings.Contains(term.Text(), "at most 19.99 USD") {
		t.Fatal(term.Text())
	}
	decide(term, false, "")
	t.Log(term.Exit(), term.Text())
	w.made()
}
