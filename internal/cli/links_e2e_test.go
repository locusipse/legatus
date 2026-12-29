//go:build darwin || linux

package cli

import (
	"encoding/json"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakehost"
	fake "github.com/locusipse/legatus/internal/fakerelease"
	"github.com/locusipse/legatus/internal/faketerm"
)

// world is an install of the real programs with two linked projects: shop,
// which exposes items, and app, which requires them.
type world struct {
	t    *testing.T
	root string
	lgs  string
	// The environment of its commands; nil is the test's own.
	env []string
	// The project folders and the repository of app.
	shop, app, repo string
	shopID          string
	// The IDs of the nodes of app.
	nodes map[string]string
}

// cmd is a command in dir with the environment of this world.
func (w *world) cmd(dir, name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = dir, w.env
	return cmd
}

// setenv sets a variable for the commands of this world. Of one that is given
// twice the last counts.
func (w *world) setenv(name, value string) { w.env = append(slices.Clip(w.env), name+"="+value) }

func (w *world) run(dir, name string, args ...string) string {
	w.t.Helper()
	cmd := w.cmd(dir, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

func (w *world) forma(dir string, args ...string) string {
	w.t.Helper()
	return w.run(dir, w.lgs, append([]string{"forma"}, args...)...)
}

func (w *world) commit(folder, message string) {
	w.t.Helper()
	w.run(folder, "git", "add", "--all", "graph", "project.json")
	w.run(folder, "git", "commit", "-q", "-m", message)
}

func (w *world) head(folder string) string {
	w.t.Helper()
	return strings.TrimSpace(w.run(folder, "git", "rev-parse", "HEAD"))
}

// node writes a node of a project's graph.
func (w *world) node(folder, id, kind, name, parent string, more map[string]any) {
	w.t.Helper()
	m := map[string]any{"forma": "node", "version": 1, "id": id, "kind": kind, "name": name, "parent": parent, "files": []any{}}
	for k, v := range more {
		m[k] = v
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		w.t.Fatal(err)
	}
	p := filepath.Join(folder, "graph", id)
	if err := os.MkdirAll(p, 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "node.json"), data, 0o644); err != nil {
		w.t.Fatal(err)
	}
}

const (
	shopSystem = "SYS-00000000-0000-7000-8000-000000000001"
	shopOrders = "LIB-00000000-0000-7000-8000-000000000002"
	appSystem  = "SYS-00000000-0000-7000-8000-000000000011"
)

// expose writes what shop's library exposes, keeping the IDs items have, and
// commits it. An item is a name and its promise.
func (w *world) expose(message string, items ...[2]string) {
	w.t.Helper()
	p := filepath.Join(w.shop, "graph", shopOrders, "node.json")
	ids := map[string]string{}
	if data, err := os.ReadFile(p); err == nil {
		var m struct {
			Exposes []struct {
				ID    string
				Names []string
			}
		}
		if err := json.Unmarshal(data, &m); err != nil {
			w.t.Fatal(err)
		}
		for _, e := range m.Exposes {
			ids[e.Names[0]] = e.ID
		}
	}
	var exposes []map[string]any
	for _, item := range items {
		e := map[string]any{"names": []string{item[0]}, "promise": item[1]}
		if id := ids[item[0]]; id != "" {
			e["id"] = id
		}
		exposes = append(exposes, e)
	}
	w.node(w.shop, shopOrders, "library", "orders", shopSystem, map[string]any{"exposes": exposes})
	for _, item := range items {
		if ids[item[0]] == "" {
			w.forma(w.shop, "id", "--expose", item[0], filepath.Join(w.shop, "graph"), shopOrders)
		}
	}
	w.commit(w.shop, message)
}

// links are app's, as forma reports them.
func (w *world) links() []string {
	w.t.Helper()
	var r struct {
		Links []struct {
			Node    string   `json:"node_name"`
			Names   []string `json:"item_names"`
			Follow  string   `json:"follow"`
			State   string   `json:"state"`
			Checked struct{ Version string }
		} `json:"links"`
	}
	out := w.forma(w.repo, "link", "list", "--json")
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		w.t.Fatal(err, out)
	}
	var all []string
	for _, l := range r.Links {
		all = append(all, strings.Join([]string{l.Node, strings.Join(l.Names, "+"), l.Follow, l.State, l.Checked.Version}, " "))
	}
	slices.Sort(all)
	return all
}

// worlds are the installs in use: each is a daemon, the tools and the builds
// of its runs, and waits much of the time.
var worlds = make(chan struct{}, max(4, runtime.NumCPU()*3/4))

// newInstall is an install of the real programs, in a home of its own, with
// lgs built with the flags of go build given. While root/hook-forma or root/hook-centurion is there, that
// program runs it first.
//
// The test then runs beside others: it sets no variable of its own process.
func newInstall(t *testing.T, replies fakehost.Replies, flags ...string) *world {
	t.Helper()
	programs := map[string]string{}
	for name, env := range map[string]string{"centurion": "LGS_E2E_CENTURION", "centuriond": "LGS_E2E_CENTURIOND", "forma": "LGS_E2E_FORMA", "planar": "LGS_E2E_PLANAR"} {
		if programs[name] = os.Getenv(env); programs[name] == "" {
			t.Skip("set LGS_E2E_CENTURION, LGS_E2E_CENTURIOND, LGS_E2E_FORMA and LGS_E2E_PLANAR to built programs")
		}
	}
	// Each world has its own home, daemon and folders, so these tests run side
	// by side, and no more of them than the machine keeps up with.
	t.Parallel()
	worlds <- struct{}{}
	t.Cleanup(func() { <-worlds })
	// A socket path is short.
	root, err := os.MkdirTemp("/tmp", "lgl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, root: root, lgs: filepath.Join(root, ".legatus", "bin", "lgs"), repo: filepath.Join(root, "app")}

	// The real lgs: a step of a run is it, with only the settings granted.
	built := filepath.Join(root, "lgs-built")
	w.run("../..", "go", append(append([]string{"build"}, flags...), "-o", built, "./cmd/lgs")...)
	program, err := os.ReadFile(built)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := hostPlatform()
	if err != nil {
		t.Fatal(err)
	}
	comps := fake.WithWorkflows(fake.Standard("1"), "legatus")
	for component, names := range map[string][]string{"centurion": {"centurion", "centuriond"}, "forma": {"forma"}, "planar": {"planar"}} {
		for _, name := range names {
			slow := ""
			if name == "forma" {
				// While root/slow is there, one change set is accepted slowly.
				slow = "if [ \"$1\" = record ] && rm '" + root + "/slow' 2>/dev/null; then echo $PPID >'" + root + "/applying'; sleep 3; fi\n"
				// And with root/slownew, one project is made slowly.
				slow += "if [ \"$1 $2\" = 'project new' ] && rm '" + root + "/slownew' 2>/dev/null; then echo $PPID >'" + root + "/applying'; sleep 3; fi\n"
			}
			if name != "planar" {
				slow += "if [ -e '" + root + "/hook-" + name + "' ]; then . '" + root + "/hook-" + name + "'; fi\n"
			}
			comps[component]["bin/"+name] = "#!/bin/sh\n" + slow + "exec '" + programs[name] + "' \"$@\"\n"
		}
	}
	source := filepath.Join("..", "..", "workflows")
	files, err := filepath.Glob(filepath.Join(source, "*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range append(files, filepath.Join(source, "workflows.json")) {
		if st, err := os.Stat(p); err != nil || st.IsDir() || strings.HasSuffix(p, "_eval.lua") {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(source, p)
		comps["legatus"]["share/legatus/workflows/"+filepath.ToSlash(rel)] = string(data)
	}
	release := fake.Write(t, t.TempDir(), "1", platform, comps, program)

	w.env = slices.DeleteFunc(os.Environ(), func(set string) bool {
		name, _, _ := strings.Cut(set, "=")
		return slices.Contains([]string{"LEGATUS_HOME", "LEGATUS_REPO", "FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME", "CENTURION_DATABASE", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL"}, name)
	})
	for name, value := range map[string]string{"HOME": root, "PATH": "/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM": "1", "TERM": "xterm-256color",
		"NO_COLOR": "1", "CENTURION_CLAUDE": fakehost.Script(t, root, replies)} {
		w.setenv(name, value)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitconfig"), []byte("[user]\n\tname = t\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.run(root, built, "install", "--from-dir", release, "--fresh")
	// Uninstall stops the daemon this test's commands started.
	t.Cleanup(func() { w.run(root, w.lgs, "uninstall") })
	if out := w.run(root, w.lgs, "check"); !strings.Contains(out, "the install is sound") {
		t.Fatal(out)
	}
	return w
}

func newWorld(t *testing.T, replies fakehost.Replies) *world {
	t.Helper()
	w := newInstall(t, replies)
	root := w.root
	for _, name := range []string{"shop", "app"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		w.run(dir, "git", "init", "-q")
		w.run(dir, "git", "commit", "-q", "--allow-empty", "-m", "start")
		w.forma(dir, "project", "new", "--name", name)
	}
	var projects []struct{ ID, Name, Folder string }
	out := w.forma(root, "project", "list", "--json")
	if err := json.Unmarshal([]byte(out), &projects); err != nil {
		t.Fatal(err, out)
	}
	for _, p := range projects {
		if p.Name == "shop" {
			w.shop, w.shopID = p.Folder, p.ID
		} else {
			w.app = p.Folder
		}
	}
	product := func(folder string) string {
		found, _ := filepath.Glob(filepath.Join(folder, "graph", "PROD-*"))
		return filepath.Base(found[0])
	}
	w.node(w.shop, shopSystem, "system", "core", product(w.shop), nil)
	w.expose("orders",
		[2]string{"create_order", "creates an order from a cart"},
		[2]string{"cancel_order", "cancels an order"},
		[2]string{"list_orders", "lists every order"},
		[2]string{"price", "prices a cart in cents"})

	w.node(w.app, appSystem, "system", "core", product(w.app), nil)
	w.nodes = map[string]string{}
	for i, n := range []struct{ name, item, intent string }{
		{"checkout", "create_order", "checks out a cart by creating an order"},
		{"refunds", "cancel_order", "refunds a customer by cancelling the order"},
		{"reports", "list_orders", "reports on the orders"},
		{"basket", "price", "shows the price of a basket in cents"},
	} {
		id := "LIB-00000000-0000-7000-8000-00000000002" + string(rune('0'+i))
		w.nodes[n.name] = id
		w.node(w.app, id, "library", n.name, appSystem, map[string]any{"intent": n.intent})
	}
	w.commit(w.app, "nodes")
	for name, item := range map[string]string{"checkout": "create_order", "refunds": "cancel_order", "reports": "list_orders"} {
		w.forma(w.repo, "link", "add", w.nodes[name], w.shopID, item)
	}
	w.forma(w.repo, "link", "add", "--pin", w.nodes["basket"], w.shopID, "price")
	return w
}

// write writes a file under the person's home.
func (w *world) write(name, text string) {
	w.t.Helper()
	p := filepath.Join(w.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// command is a run of lgs in app's repository.
func (w *world) command(args ...string) *exec.Cmd {
	return w.cmd(w.repo, w.lgs, args...)
}

func (w *world) start(args ...string) *faketerm.Terminal {
	w.t.Helper()
	return faketerm.Start(w.t, w.command(args...))
}

// decide answers the approval on the screen: approve, or reject with reason.
func decide(term *faketerm.Terminal, approve bool, reason string) {
	// A question takes keys once it has been on the screen a moment.
	time.Sleep(700 * time.Millisecond)
	if approve {
		term.Send("a")
	} else {
		term.Send("r")
	}
	time.Sleep(100 * time.Millisecond)
	term.Send(reason)
	time.Sleep(100 * time.Millisecond)
	term.Send("\r")
	time.Sleep(100 * time.Millisecond)
	term.Send("y")
}

var followID = regexp.MustCompile(`lgs follow ([A-Za-z0-9_-]+)`)

func finished(t *testing.T, term *faketerm.Terminal, want string) {
	t.Helper()
	if code := term.Exit(); code != ExitOK || !strings.Contains(flat(term.Text()), want) {
		t.Fatalf("exit %d, want %q in\n%s", code, want, term.Text())
	}
	if strings.Contains(strings.ToLower(term.Text()), "workflow") {
		t.Error("the person is told of a workflow:\n" + term.Text())
	}
}

var escapes = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

// flat is the text of a screen as one line, without its drawing.
func flat(text string) string {
	return strings.Join(strings.Fields(escapes.ReplaceAllString(text, " ")), " ")
}

func TestRepairAndCatchUpWithTheRealPrograms(t *testing.T) {
	replies := fakehost.Replies{
		Repair: map[string][]fakehost.Repair{
			"create_order": {{Items: []string{"price"}, Why: "first guess"}, {Items: []string{"place_order"}, Why: "it places the order"}},
			"cancel_order": {{Why: "nothing cancels"}},
			"list_orders":  {{Items: []string{"open_orders", "closed_orders"}, Why: "it was split"}},
		},
		CatchUp: []fakehost.CatchUp{
			{Edits: []fakehost.Edit{{Node: "core.basket", Manifest: map[string]any{"intent": "shows the price in euros"}}}, Why: "first draft"},
			{Edits: []fakehost.Edit{{Node: "core.basket", Manifest: map[string]any{"intent": "shows the price of a basket with its currency"}}}, Why: "the price has a currency"},
		},
	}
	w := newWorld(t, replies)
	healthy := w.links()

	// The steps have an empty home. They commit as git does here, with what a
	// folder's own settings say, and ignore what the person ignores.
	w.run(w.app, "git", "config", "user.name", "Own")
	w.write(".config/git/ignore", "junk\n")
	w.write(strings.TrimPrefix(w.app, w.root)+"/graph/junk", "")
	mine := func() {
		t.Helper()
		if who := w.run(w.app, "git", "log", "-1", "--format=%an <%ae> %cn"); who != "Own <t@example.invalid> Own\n" {
			t.Fatal(who)
		}
	}

	// Nothing broken: it says so and starts nothing.
	out := w.run(w.repo, w.lgs, "repair")
	if !strings.Contains(out, "no link is broken in app") || followID.MatchString(out) {
		t.Fatal(out)
	}
	if out = w.run(w.repo, w.lgs, "repair", "--all"); !strings.Contains(out, "no link is broken in app, shop") {
		t.Fatal(out)
	}
	out = w.run(w.repo, w.lgs, "catch-up")
	if !strings.Contains(out, "no pinned link of app is behind") {
		t.Fatal(out)
	}

	// A rename: leave, come back by starting again, reject with words,
	// approve the next proposal.
	w.expose("rename",
		[2]string{"place_order", "places an order from a cart"},
		[2]string{"cancel_order", "cancels an order"},
		[2]string{"list_orders", "lists every order"},
		[2]string{"price", "prices a cart in cents"})
	before := w.head(w.app)
	term := w.start("repair")
	term.Wait("first guess")
	term.Send("q")
	if code := term.Exit(); code != ExitOK || !followID.MatchString(term.Text()) {
		t.Fatal(code, term.Text())
	}
	if !strings.Contains(term.Text(), "at most 3 model turns") {
		t.Fatal(term.Text())
	}
	term = w.start("repair")
	term.Wait("first guess")
	if !strings.Contains(term.Text(), "already under way") {
		t.Fatal(term.Text())
	}
	decide(term, false, "that only prices")
	term.Wait("it places the order")
	if w.head(w.app) != before {
		t.Fatal("changed before the approval")
	}
	decide(term, true, "")
	finished(t, term, "1 link repaired.")
	mine()
	want := slices.Clone(healthy)
	want[1] = "core.checkout place_order latest current 0.1.0"
	if got := w.links(); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if status := w.run(w.app, "git", "status", "--porcelain"); status != "" {
		t.Fatal(status)
	}

	// A removal: rejected without words, then stopped, then a project that
	// changes while it is shown, then approved. Only the last changes app.
	w.expose("removal",
		[2]string{"place_order", "places an order from a cart"},
		[2]string{"list_orders", "lists every order"},
		[2]string{"price", "prices a cart in cents"})
	before = w.head(w.app)
	term = w.start("repair")
	term.Wait("nothing replaces it")
	decide(term, false, "")
	finished(t, term, "0 links repaired.")
	term = w.start("repair")
	term.Wait("nothing replaces it")
	term.Send("q")
	term.Exit()
	id := followID.FindStringSubmatch(term.Text())[1]
	if out := w.run(w.repo, w.lgs, "follow", "--stop", id); !strings.Contains(out, "stopped") {
		t.Fatal(out)
	}
	term = w.start("repair")
	term.Wait("nothing replaces it")
	w.expose("meanwhile",
		[2]string{"place_order", "places an order from a cart, once"},
		[2]string{"list_orders", "lists every order"},
		[2]string{"price", "prices a cart in cents"})
	decide(term, true, "")
	finished(t, term, "a project changed")
	if w.head(w.app) != before {
		t.Fatal("app was changed")
	}
	term = w.start("repair")
	term.Wait("nothing replaces it")
	decide(term, true, "")
	finished(t, term, "1 link repaired.")
	if got := w.links(); len(got) != 3 || strings.Contains(strings.Join(got, "\n"), "cancel_order") {
		t.Fatal(got)
	}

	// A split, repaired without a terminal and approved by the command it
	// prints.
	w.expose("split",
		[2]string{"place_order", "places an order from a cart, once"},
		[2]string{"open_orders", "lists open orders"},
		[2]string{"closed_orders", "lists closed orders"},
		[2]string{"price", "prices a cart in cents"})
	var printed syncBuffer
	cmd := w.command("repair")
	cmd.Stdout, cmd.Stderr = &printed, &printed
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// A failure below leaves no command of this test running.
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	printed.wait(t, "lgs centurion gate reject ")
	gate := regexp.MustCompile(`lgs centurion gate approve (\S+)`).FindStringSubmatch(printed.String())[1]
	w.run(w.repo, w.lgs, "centurion", "gate", "approve", gate)
	if err := cmd.Wait(); err != nil || !strings.Contains(printed.String(), "1 link repaired.") {
		t.Fatal(err, printed.String())
	}
	got := strings.Join(w.links(), "\n")
	for _, name := range []string{"core.reports open_orders latest current", "core.reports closed_orders latest current"} {
		if !strings.Contains(got, name) {
			t.Fatal(got)
		}
	}
	if strings.Contains(got, "list_orders") {
		t.Fatal(got)
	}

	// A new version that touches nothing used: no model, one approval.
	rest := [][2]string{{"place_order", "places an order from a cart, once"}, {"open_orders", "lists open orders, newest first"}, {"closed_orders", "lists closed orders"}}
	w.expose("another item", append(slices.Clone(rest), [2]string{"price", "prices a cart in cents"})...)
	w.forma(w.shop, "project", "version", w.shopID, "0.2.0")
	before = w.head(w.app)
	term = w.start("catch-up")
	term.Wait("Rejecting changes nothing")
	if !strings.Contains(term.Text(), "no model is called") {
		t.Fatal(term.Text())
	}
	decide(term, true, "")
	finished(t, term, "1 link moved.")
	if got := strings.Join(w.links(), "\n"); !strings.Contains(got, "core.basket price pinned current 0.2.0") || w.head(w.app) == before {
		t.Fatal(got)
	}

	// The item used changes: a draft, rejected with words, another, approved.
	w.expose("currency", append(slices.Clone(rest), [2]string{"price", "prices a cart, with its currency"})...)
	w.forma(w.shop, "project", "version", w.shopID, "0.3.0")
	before = w.head(w.app)
	term = w.start("catch-up")
	term.Wait("first draft")
	decide(term, false, "not in euros")
	term.Wait("the price has a currency")
	if w.head(w.app) != before {
		t.Fatal("changed before the approval")
	}
	decide(term, true, "")
	finished(t, term, "with the fixes")
	mine()
	data, err := os.ReadFile(filepath.Join(w.app, "graph", w.nodes["basket"], "node.json"))
	if err != nil || !strings.Contains(string(data), "with its currency") {
		t.Fatal(err, string(data))
	}
	if got := strings.Join(w.links(), "\n"); !strings.Contains(got, "core.basket price pinned current 0.3.0") {
		t.Fatal(got)
	}
	if status := w.run(w.app, "git", "status", "--porcelain"); status != "" {
		t.Fatal(status)
	}
	if out := w.run(w.repo, w.lgs, "catch-up"); !strings.Contains(out, "no pinned link of app is behind") {
		t.Fatal(out)
	}
}

// killDaemon kills the daemon this world's commands started.
func (w *world) killDaemon() {
	w.t.Helper()
	data, err := os.ReadFile(filepath.Join(w.root, ".legatus", "centurion", "data", "centurion.db.serve.lock"))
	if err != nil {
		w.t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || !strings.Contains(w.run(w.root, "ps", "-o", "command=", "-p", strconv.Itoa(pid)), w.root) {
		w.t.Fatal("not this test's daemon", pid, err)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		w.t.Fatal(err)
	}
}

// whileApplying approves what the screen shows and gives the ID of the step's
// process once it is making the change.
func (w *world) whileApplying(term *faketerm.Terminal) int {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.root, "slow"), nil, 0o600); err != nil {
		w.t.Fatal(err)
	}
	decide(term, true, "")
	return w.applying(term)
}

// applying waits for a step of term's run to be making a change, and gives the
// ID of its process.
func (w *world) applying(term *faketerm.Terminal) int {
	w.t.Helper()
	var applying []byte
	for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		// The step's process writes its ID there.
		if applying, _ = os.ReadFile(filepath.Join(w.root, "applying")); strings.HasSuffix(string(applying), "\n") {
			break
		}
		if time.Now().After(deadline) {
			w.t.Fatal("nothing was applied:\n" + term.Text())
		}
	}
	os.Remove(filepath.Join(w.root, "applying"))
	pid, err := strconv.Atoi(strings.TrimSpace(string(applying)))
	if err != nil {
		w.t.Fatal(err)
	}
	return pid
}

// killStep kills the step of this test with the ID pid.
func (w *world) killStep(pid int) {
	w.t.Helper()
	if command := w.run(w.root, "ps", "-o", "command=", "-p", strconv.Itoa(pid)); !strings.Contains(command, "lgs step ") {
		w.t.Fatal("not the step of this test", pid, command)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		w.t.Fatal(err)
	}
}

// killWhileApplying approves what the screen shows and kills the daemon while
// the change is being made, and the step that makes it when step is true.
func (w *world) killWhileApplying(term *faketerm.Terminal, step bool) {
	w.t.Helper()
	pid := w.whileApplying(term)
	w.killDaemon()
	if step {
		w.killStep(pid)
	}
}

func TestADaemonThatDiesDuringAnApply(t *testing.T) {
	t.Parallel()
	for name, step := range map[string]bool{"the daemon alone": false, "the daemon and the step": true} {
		t.Run(name, func(t *testing.T) { dieDuringAnApply(t, step) })
	}
}

func dieDuringAnApply(t *testing.T, step bool) {
	t.Helper()
	w := newWorld(t, fakehost.Replies{
		Repair:  map[string][]fakehost.Repair{"create_order": {{Items: []string{"place_order"}, Why: "it places the order"}}},
		CatchUp: []fakehost.CatchUp{{Edits: []fakehost.Edit{{Node: "core.basket", Manifest: map[string]any{"intent": "shows the price with its currency"}}}, Why: "a currency"}},
	})
	rest := [][2]string{{"place_order", "places an order from a cart"}, {"cancel_order", "cancels an order"}, {"list_orders", "lists every order"}}
	commits := func() int { return strings.Count(w.run(w.app, "git", "log", "--format=%h"), "\n") }

	w.expose("rename", append(slices.Clone(rest), [2]string{"price", "prices a cart in cents"})...)
	before := commits()
	term := w.start("repair")
	term.Wait("it places the order")
	w.killWhileApplying(term, step)
	w.waitLong(term, "1 link repaired.")
	finished(t, term, "1 link repaired.")
	if got := strings.Join(w.links(), "\n"); !strings.Contains(got, "core.checkout place_order latest current") || commits() != before+3 {
		t.Fatal(commits()-before, got)
	}

	w.expose("currency", append(slices.Clone(rest), [2]string{"price", "prices a cart, with its currency"})...)
	before = commits()
	term = w.start("catch-up")
	term.Wait("a currency")
	w.killWhileApplying(term, step)
	w.waitLong(term, "with the fixes")
	finished(t, term, "with the fixes")
	if got := strings.Join(w.links(), "\n"); !strings.Contains(got, "core.basket price pinned current") || commits() != before+3 {
		t.Fatal(commits()-before, got)
	}
}

// A turn that fails is charged what it said, else its whole budget, so that no
// run costs more than its limit.
func TestFailedTurnsCountAgainstTheLimit(t *testing.T) {
	t.Parallel()
	for name, x := range map[string]struct {
		reply   fakehost.Repair
		budgets []string
	}{
		"a reply of the wrong shape": {fakehost.Repair{Fails: fakehost.FailsShape, USD: 0.9}, []string{"1", "0.1"}},
		"a host that dies":           {fakehost.Repair{Fails: fakehost.FailsDies}, []string{"1"}},
	} {
		t.Run(name, func(t *testing.T) {
			replies := map[string][]fakehost.Repair{}
			for _, item := range []string{"create_order", "cancel_order", "list_orders"} {
				replies[item] = []fakehost.Repair{x.reply}
			}
			w := newWorld(t, fakehost.Replies{Repair: replies})
			w.expose("all gone", [2]string{"price", "prices a cart in cents"})
			out := w.run(w.repo, w.lgs, "repair", "--max-cost", "1")
			budgets, err := fakehost.Budgets(w.root)
			for i, b := range budgets {
				v, err := strconv.ParseFloat(b, 64)
				if err != nil {
					t.Fatal(b, err)
				}
				budgets[i] = strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
			}
			if err != nil || !slices.Equal(budgets, x.budgets) || !strings.Contains(out, "the cost limit was reached") {
				t.Fatal(err, budgets, out)
			}
		})
	}
}

// waitLong waits as long as a daemon may take to run a step again.
func (w *world) waitLong(term *faketerm.Terminal, text string) {
	w.t.Helper()
	start := time.Now()
	for !strings.Contains(flat(term.Text()), text) && time.Since(start) < 7*time.Minute {
		time.Sleep(200 * time.Millisecond)
	}
	w.t.Log("finished after", time.Since(start))
}

// A step that dies during an apply leaves part of the change: the run fails and
// says so, and the command run again puts it back.
func TestAStepThatDiesDuringAnApply(t *testing.T) {
	w := newWorld(t, fakehost.Replies{
		Repair:  map[string][]fakehost.Repair{"create_order": {{Items: []string{"place_order"}, Why: "it places the order"}}},
		CatchUp: []fakehost.CatchUp{{Edits: []fakehost.Edit{{Node: "core.basket", Manifest: map[string]any{"intent": "shows the price with its currency"}}}, Why: "a currency"}},
	})
	rest := [][2]string{{"place_order", "places an order from a cart"}, {"cancel_order", "cancels an order"}, {"list_orders", "lists every order"}}
	for _, x := range []struct{ command, shown, price string }{
		{"repair", "it places the order", "prices a cart in cents"},
		{"catch-up", "a currency", "prices a cart, with its currency"},
	} {
		w.expose(x.command, append(slices.Clone(rest), [2]string{"price", x.price})...)
		before := w.head(w.app)
		term := w.start(x.command)
		term.Wait(x.shown)
		w.killStepWhileApplying(term)
		code := term.Exit()
		text := flat(term.Text())
		if code != ExitFailed || !strings.Contains(text, "was cut short") || strings.Contains(text, "Nothing was changed") {
			t.Fatalf("exit %d\n%s", code, term.Text())
		}
		again := w.start(x.command)
		again.Wait(x.shown)
		if !strings.Contains(flat(again.Text()), "it is as it was before the change") || w.head(w.app) != before {
			t.Fatal(again.Text())
		}
		decide(again, true, "")
		if code := again.Exit(); code != ExitOK {
			t.Fatal(code, again.Text())
		}
	}
}

// killStepWhileApplying approves what the screen shows and kills the step that
// makes the change while it makes it.
func (w *world) killStepWhileApplying(term *faketerm.Terminal) {
	w.t.Helper()
	w.killStep(w.whileApplying(term))
}

// A repair commits in its project, which a later link of the same run may
// require: a chain of projects is repaired in one run.
func TestAChainOfProjectsIsRepairedInOneRun(t *testing.T) {
	w := newWorld(t, fakehost.Replies{Repair: map[string][]fakehost.Repair{
		"create_order": {{Items: []string{"place_order"}, Why: "it places the order"}},
		"keep":         {{Items: []string{"save"}, Why: "it saves"}},
	}})
	base := filepath.Join(w.root, "base")
	if err := os.Mkdir(base, 0o755); err != nil {
		t.Fatal(err)
	}
	w.run(base, "git", "init", "-q")
	w.run(base, "git", "commit", "-q", "--allow-empty", "-m", "start")
	w.forma(base, "project", "new", "--name", "base")
	var projects []struct{ ID, Name, Folder string }
	out := w.forma(w.root, "project", "list", "--json")
	if err := json.Unmarshal([]byte(out), &projects); err != nil {
		t.Fatal(err, out)
	}
	var id, folder string
	for _, p := range projects {
		if p.Name == "base" {
			id, folder = p.ID, p.Folder
		}
	}
	const system = "SYS-00000000-0000-7000-8000-000000000031"
	const library = "LIB-00000000-0000-7000-8000-000000000032"
	found, _ := filepath.Glob(filepath.Join(folder, "graph", "PROD-*"))
	w.node(folder, system, "system", "core", filepath.Base(found[0]), nil)
	expose := func(name string) {
		w.node(folder, library, "library", "store", system, map[string]any{"exposes": []any{map[string]any{"names": []string{name}, "promise": "keeps a record"}}})
		w.forma(folder, "id", "--expose", name, filepath.Join(folder, "graph"), library)
		w.commit(folder, name)
	}
	expose("keep")
	// Not the node that shop exposes from, which expose writes anew.
	const writer = "LIB-00000000-0000-7000-8000-000000000003"
	w.node(w.shop, writer, "library", "writer", shopSystem, map[string]any{"intent": "writes orders down"})
	w.commit(w.shop, "writer")
	w.forma(filepath.Join(w.root, "shop"), "link", "add", writer, id, "keep")
	expose("save")
	w.expose("rename",
		[2]string{"place_order", "places an order from a cart"},
		[2]string{"cancel_order", "cancels an order"},
		[2]string{"list_orders", "lists every order"},
		[2]string{"price", "prices a cart in cents"})

	term := w.start("repair", "--all")
	term.Wait("it saves")
	decide(term, true, "")
	term.Wait("it places the order")
	decide(term, true, "")
	finished(t, term, "2 links repaired.")
}

// The files of a change that git ignores are put back with it, after a stop
// and after a killed step, and forma still reads the graph.
func TestIgnoredFilesWithTheRealPrograms(t *testing.T) {
	w := newWorld(t, fakehost.Replies{
		Repair:  map[string][]fakehost.Repair{"create_order": {{Items: []string{"place_order"}, Why: "it places the order"}}},
		CatchUp: []fakehost.CatchUp{{Edits: []fakehost.Edit{{Node: "core.basket", Manifest: map[string]any{"intent": "shows the price with its currency"}}}, Why: "a currency"}},
	})
	if err := os.WriteFile(filepath.Join(w.app, ".git", "info", "exclude"), []byte("*.diff\n*.md\n.DS_Store\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	graph := func() []string {
		t.Helper()
		var out []string
		err := filepath.WalkDir(filepath.Join(w.app, "graph"), func(p string, _ fs.DirEntry, err error) error {
			out = append(out, p)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	rest := [][2]string{{"place_order", "places an order from a cart"}, {"cancel_order", "cancels an order"}, {"list_orders", "lists every order"}}
	for _, x := range []struct{ command, shown, price, done string }{
		{"repair", "it places the order", "prices a cart in cents", "1 link repaired."},
		{"catch-up", "a currency", "prices a cart, with its currency", "with the fixes"},
	} {
		w.expose(x.command, append(slices.Clone(rest), [2]string{"price", x.price})...)
		before, was := w.head(w.app), graph()

		// Stopped while the change is made.
		term := w.start(x.command)
		w.waitLong(term, x.shown)
		term.Send("q")
		term.Exit()
		id := followID.FindStringSubmatch(term.Text())[1]
		term = w.start(x.command)
		w.waitLong(term, x.shown)
		step := w.whileApplying(term)
		w.run(w.repo, w.lgs, "follow", "--stop", id)
		term.Exit()
		// The step puts the change back. On a busy machine it may be killed
		// before it has, and the next command does.
		journals := filepath.Join(w.root, ".legatus", "work", "applying", "*.json")
		for deadline := time.Now().Add(60 * time.Second); syscall.Kill(step, 0) == nil; time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the stopped step goes on")
			}
		}
		if left, _ := filepath.Glob(journals); len(left) == 0 {
			if w.head(w.app) != before || !slices.Equal(graph(), was) {
				t.Fatal("not put back:", graph())
			}
			w.links()
		} else {
			t.Log("the stopped step was killed before it put the change back")
		}

		// Its step killed while the change is made.
		term = w.start(x.command)
		w.waitLong(term, x.shown)
		if w.head(w.app) != before || !slices.Equal(graph(), was) {
			t.Fatal("not put back by the next command:", graph())
		}
		w.killStepWhileApplying(term)
		if code := term.Exit(); code != ExitFailed || !strings.Contains(flat(term.Text()), "was cut short") {
			t.Fatalf("exit %d\n%s", code, term.Text())
		}
		// The commands of the dead step end before the next one puts it back.
		again := w.start(x.command)
		w.waitLong(again, x.shown)
		if !strings.Contains(flat(again.Text()), "it is as it was before the change") || w.head(w.app) != before || !slices.Equal(graph(), was) {
			t.Fatal(again.Text(), graph())
		}
		w.links()
		decide(again, true, "")
		finished(t, again, x.done)
		if status := w.run(w.app, "git", "status", "--porcelain"); status != "" {
			t.Fatal(status)
		}
	}
}

// An apply that cannot read the project is not said to be cut short, and what
// was left is reported, also when a later step is.
func TestAFailedRepairReportsWhatWasLeft(t *testing.T) {
	w := newWorld(t, fakehost.Replies{Repair: map[string][]fakehost.Repair{
		"create_order": {{Items: []string{"place_order"}, Why: "it places the order"}},
		"cancel_order": {{Why: "nothing cancels"}},
	}})
	w.expose("two", [2]string{"place_order", "places an order from a cart"}, [2]string{"list_orders", "lists every order"}, [2]string{"price", "prices a cart in cents"})
	second := func() *faketerm.Terminal {
		t.Helper()
		term := w.start("repair")
		term.Wait("it places the order")
		decide(term, false, "")
		term.Wait("nothing replaces it")
		return term
	}
	before := w.head(w.app)

	// Forma refuses a graph with a file it does not know.
	term := second()
	note := filepath.Join(w.app, "graph", w.nodes["reports"], "note.txt")
	if err := os.WriteFile(note, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	decide(term, true, "")
	finished(t, term, "0 links repaired.")
	text := flat(term.Text())
	if strings.Contains(text, "cut short") || !strings.Contains(text, `Left "core.checkout"`) || !strings.Contains(text, `Left "core.refunds"`) ||
		!strings.Contains(text, "nothing was changed") || w.head(w.app) != before {
		t.Fatal(term.Text())
	}
	if err := os.Remove(note); err != nil {
		t.Fatal(err)
	}

	term = second()
	w.killStepWhileApplying(term)
	code := term.Exit()
	text = flat(term.Text())
	if code != ExitFailed || !strings.Contains(text, "was cut short") || !strings.Contains(text, `Left "core.checkout"`) {
		t.Fatalf("exit %d\n%s", code, term.Text())
	}
}
