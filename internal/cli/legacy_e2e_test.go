//go:build darwin || linux

package cli

// For runs that an earlier lgs left open: remove with legacy.go.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/faketerm"
	"github.com/locusipse/legatus/internal/links"
)

// earlier is the last commit whose lgs ran repair, catch-up and onboarding
// itself.
const earlier = "4379fb701"

// The project whose run `--stop` stops is found in forma's list alone: by name
// or ID, or by the repository or folder the person stands in.
func TestTheProjectToStopIsFoundInTheList(t *testing.T) {
	root := t.TempDir()
	repo, tree, folder := filepath.Join(root, "repo"), filepath.Join(root, "tree"), filepath.Join(root, "desk")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "HOME="+root, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	git("init", "-q", repo)
	git("-C", repo, "commit", "-q", "--allow-empty", "-m", "start")
	git("-C", repo, "worktree", "add", "-q", tree)
	for _, dir := range []string{filepath.Join(repo, "sub"), filepath.Join(tree, "sub"), folder} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	list := []links.Project{
		{ID: "PRJ-app", Name: "app", Folder: folder, Repositories: []links.Repository{{Name: "repo", Path: repo}, {Name: "gone"}}},
		{ID: "PRJ-web", Name: "web", Folder: filepath.Join(root, "web")},
	}
	for _, c := range []struct{ dir, ref, want string }{
		{root, "app", "PRJ-app"}, {root, "PRJ-web", "PRJ-web"}, {root, "repo", ""}, {root, "", ""},
		{repo, "", "PRJ-app"}, {filepath.Join(repo, "sub"), "", "PRJ-app"}, {filepath.Join(tree, "sub"), "", "PRJ-app"},
		{folder, "", "PRJ-app"}, {repo, "other", ""},
	} {
		t.Chdir(c.dir)
		var got []string
		for _, p := range meant(t.Context(), list, c.ref) {
			got = append(got, p.ID)
		}
		if strings.Join(got, ",") != c.want {
			t.Errorf("%q in %s: %q", c.ref, c.dir, got)
		}
	}
}

// updated is an install made by the lgs of earlier, and update replaces it
// with the lgs and the workflows of this tree.
func updated(t *testing.T, replies fakehost.Replies) (w *world, update func()) {
	t.Helper()
	return updatedFrom(t, earlier, replies)
}

func updatedFrom(t *testing.T, commit string, replies fakehost.Replies) (w *world, update func()) {
	t.Helper()
	tree := t.TempDir()
	archive := filepath.Join(tree, "tree.tar")
	if out, err := exec.Command("git", "-C", "../..", "archive", "-o", archive, commit).CombinedOutput(); err != nil {
		t.Skip("the earlier lgs is not in this clone:", string(out))
	}
	if out, err := exec.Command("tar", "-xf", archive, "-C", tree).CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	w = newInstallOf(t, tree, replies)
	return w, func() {
		t.Helper()
		w.update(filepath.Join("..", ".."))
	}
}

// update replaces an install with the lgs and the workflows of the tree.
func (w *world) update(tree string) {
	t := w.t
	t.Helper()
	programs := map[string]string{}
	for name, env := range map[string]string{"centurion": "LGS_E2E_CENTURION", "centuriond": "LGS_E2E_CENTURIOND", "forma": "LGS_E2E_FORMA", "planar": "LGS_E2E_PLANAR"} {
		programs[name] = os.Getenv(env)
	}
	release := w.releaseOf(tree, "2", programs)
	w.run(w.root, w.lgs, "install", "--from-dir", release)
	if out := w.run(w.root, w.lgs, "check"); !strings.Contains(out, "the install is sound") {
		t.Fatal(out)
	}
	// A daemon of the earlier release does not outlive the update: the
	// install stops an idle one, and one that holds a run stays.
	lock, err := os.ReadFile(filepath.Join(w.root, ".legatus", "centurion", "data", "centurion.db.serve.lock"))
	if err == nil && strings.TrimSpace(string(lock)) != "" {
		w.killDaemon()
	}
}

// A repair left waiting before the update goes on after it: its second
// proposal is made by a workflow it starts then.
func TestARepairLeftByAnEarlierLgsFinishes(t *testing.T) {
	w, update := updated(t, fakehost.Replies{Repair: map[string][]fakehost.Repair{
		"create_order": {{Items: []string{"place_order"}, Why: "it places the order"}},
		"cancel_order": {{Why: "nothing cancels"}},
	}})
	w.linkedProjects()
	w.expose("changes",
		[2]string{"place_order", "places an order from a cart"},
		[2]string{"list_orders", "lists every order"},
		[2]string{"price", "prices a cart in cents"})
	term := w.start("repair")
	term.Wait("it places the order")
	term.Send("q")
	term.Exit()

	update()

	term = w.start("repair")
	term.Wait("it places the order")
	if !strings.Contains(flat(term.Text()), "started before the update") {
		t.Fatal(term.Text())
	}
	decide(term, true, "")
	term.Wait("nothing replaces it")
	decide(term, true, "")
	finished(t, term, "2 links repaired.")
	if got := strings.Join(w.links(), "\n"); !strings.Contains(got, "core.checkout place_order latest current") || strings.Contains(got, "cancel_order") {
		t.Fatal(got)
	}
}

// The same of a catch-up: the draft after the person's words is made by a
// workflow the run starts after the update.
func TestACatchUpLeftByAnEarlierLgsFinishes(t *testing.T) {
	w, update := updated(t, fakehost.Replies{CatchUp: []fakehost.CatchUp{
		{Edits: []fakehost.Edit{{Node: "core.basket", Manifest: map[string]any{"intent": "shows the price in euros"}}}, Why: "first draft"},
		{Edits: []fakehost.Edit{{Node: "core.basket", Manifest: map[string]any{"intent": "shows the price of a basket with its currency"}}}, Why: "the price has a currency"},
	}})
	w.linkedProjects()
	w.expose("priced",
		[2]string{"create_order", "creates an order from a cart"},
		[2]string{"cancel_order", "cancels an order"},
		[2]string{"list_orders", "lists every order"},
		[2]string{"price", "prices a cart in cents and names the currency"})
	term := w.start("catch-up")
	term.Wait("first draft")
	term.Send("q")
	term.Exit()

	update()

	term = w.start("catch-up")
	term.Wait("first draft")
	decide(term, false, "name the currency")
	term.Wait("the price has a currency")
	decide(term, true, "")
	finished(t, term, "brought forward")
}

// The same of an onboarding, to its end.
func TestAnOnboardingLeftByAnEarlierLgsFinishes(t *testing.T) {
	w, update := updated(t, groupings())
	folder := w.folder()
	term := faketerm.Start(t, w.lgsIn(folder, "."))
	term.Wait("go into 1 projects")
	term.Send("q")
	term.Exit()

	update()

	// From beside the folder, naming it, in other letters where the disk takes
	// them for the same folder: the same run.
	named, _ := otherCase(w.root, filepath.Base(folder))
	term = faketerm.Start(t, w.lgsIn(w.root, ".", named))
	term.Wait("go into 1 projects")
	if !strings.Contains(flat(term.Text()), "started before the update") {
		t.Fatal(term.Text())
	}
	decide(term, false, "they ship apart")
	term.Wait("go into 4 projects")
	approve(term)
	term.Wait("Which projects should be extracted")
	answer(term, "none")
	finished(t, term, "4 projects made.")
	w.made()
}

// A change that a step of an earlier lgs left half made, which forma does not
// read, is put back by the next repair.
func TestAChangeLeftHalfMadeByAnEarlierLgsIsPutBack(t *testing.T) {
	w, update := updated(t, fakehost.Replies{Repair: map[string][]fakehost.Repair{"create_order": {{Items: []string{"place_order"}, Why: "it places the order"}}}})
	w.linkedProjects()
	w.expose("rename",
		[2]string{"place_order", "places an order from a cart"},
		[2]string{"cancel_order", "cancels an order"},
		[2]string{"list_orders", "lists every order"},
		[2]string{"price", "prices a cart in cents"})
	before := w.head(w.app)
	term := w.start("repair")
	term.Wait("it places the order")
	w.killStep(w.whileApplying(term))
	term.Exit()

	update()

	again := w.start("repair")
	again.Wait("it places the order")
	if !strings.Contains(flat(again.Text()), "it is as it was before the change") || w.head(w.app) != before {
		t.Fatal(again.Text())
	}
	decide(again, true, "")
	finished(t, again, "1 link repaired.")
}

// A plan of projects that an earlier lgs was carrying out when its step died is
// carried out by the next 'lgs .', which forma could not know of.
func TestAPlanApprovedUnderAnEarlierLgsIsCarriedOut(t *testing.T) {
	replies := groupings()
	replies.Onboard["billing"] = replies.Onboard["billing"][1:]
	w, update := updated(t, replies)
	folder := w.folder()
	term := faketerm.Start(t, w.lgsIn(folder, "."))
	term.Wait("go into 4 projects")
	approve(term)
	term.Wait("Which projects should be extracted")
	if err := os.WriteFile(filepath.Join(w.root, "slownew"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	answer(term, "none")
	w.killStep(w.applying(term))
	term.Exit()

	update()

	// A limit that is mistyped starts nothing of the old plan.
	for _, bad := range [][]string{{".", "--max-cost", "0.o1"}, {".", "--max-cost", "0.01"}, {".", "--max-cots", "1"}} {
		cmd := w.cmd(folder, w.lgs, bad...)
		if out, err := cmd.CombinedOutput(); cmd.ProcessState.ExitCode() != ExitUsage || strings.Contains(string(out), "carrying out") {
			t.Fatal(bad, err, string(out))
		}
	}

	named, _ := otherCase(w.root, filepath.Base(folder))
	out := w.run(w.root, w.lgs, ".", named)
	if !strings.Contains(out, "carrying out the rest of the approved plan") || !strings.Contains(out, "already in a project; no model is called") {
		t.Fatal(out)
	}
	w.made()
}

// --stop stops a run that an earlier lgs left open, and the next command starts
// forma's.
func TestARunLeftByAnEarlierLgsIsStopped(t *testing.T) {
	replies := groupings()
	replies.Repair = map[string][]fakehost.Repair{
		"create_order": {{Items: []string{"place_order"}, Why: "it places the order"}},
		"cancel_order": {{Why: "nothing cancels"}},
	}
	w, update := updated(t, replies)
	folder := w.folder()
	w.linkedProjects()
	w.expose("changes",
		[2]string{"place_order", "places an order from a cart"},
		[2]string{"list_orders", "lists every order"},
		[2]string{"price", "prices a cart in cents"})
	term := w.start("repair")
	term.Wait("it places the order")
	term.Send("q")
	term.Exit()
	term = faketerm.Start(t, w.lgsIn(folder, "."))
	term.Wait("go into 1 projects")
	term.Send("q")
	term.Exit()

	update()

	stop := func(dir string, args ...string) {
		t.Helper()
		out := w.run(dir, w.lgs, args...)
		if !strings.Contains(out, "stopped the run that was started before the update") {
			t.Fatal(args, out)
		}
	}
	// A run is stopped also when the design of its project cannot be read.
	node := filepath.Join(w.app, "graph", appSystem, "node.json")
	design, err := os.ReadFile(node)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(node, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	stop(w.repo, "repair", "--stop")
	if err := os.WriteFile(node, design, 0o644); err != nil {
		t.Fatal(err)
	}
	named, _ := otherCase(w.root, filepath.Base(folder))
	stop(w.root, ".", "--stop", named)
	term = w.start("repair")
	term.Wait("it places the order")
	if said := flat(term.Text()); strings.Contains(said, "started before the update") {
		t.Fatal(term.Text())
	}
	term.Send("q")
	term.Exit()
}
