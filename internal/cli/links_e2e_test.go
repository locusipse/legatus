//go:build darwin || linux

package cli

import (
	"encoding/json"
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
	// A build of this world is asked for the programs of its commands.
	asks bool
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

// releaseOf is a release, named rel, of the lgs and workflows of the source
// tree at tree, with the programs named.
func (w *world) releaseOf(tree, rel string, programs map[string]string, flags ...string) string {
	t := w.t
	t.Helper()
	// The real lgs: a step of a run is it, with only the settings granted.
	built := filepath.Join(w.root, "lgs-built-"+rel)
	w.run(tree, "go", append(append([]string{"build"}, flags...), "-o", built, "./cmd/lgs")...)
	program, err := os.ReadFile(built)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := hostPlatform()
	if err != nil {
		t.Fatal(err)
	}
	comps := fake.WithWorkflows(fake.Standard(rel), "legatus")
	for component, names := range map[string][]string{"centurion": {"centurion", "centuriond"}, "forma": {"forma"}, "planar": {"planar"}} {
		for _, name := range names {
			slow := ""
			if name == "forma" {
				// While root/slow is there, one change set is accepted slowly.
				slow = "if [ \"$1\" = record ] && rm '" + w.root + "/slow' 2>/dev/null; then echo $PPID >'" + w.root + "/applying'; sleep 3; fi\n"
				// And with root/slownew, one project is made slowly.
				slow += "if [ \"$1 $2\" = 'project new' ] && rm '" + w.root + "/slownew' 2>/dev/null; then echo $PPID >'" + w.root + "/applying'; sleep 3; fi\n"
			}
			if name != "planar" {
				slow += "if [ -e '" + w.root + "/hook-" + name + "' ]; then . '" + w.root + "/hook-" + name + "'; fi\n"
			}
			comps[component]["bin/"+name] = "#!/bin/sh\n" + slow + "exec '" + programs[name] + "' \"$@\"\n"
		}
	}
	source := filepath.Join(tree, "workflows")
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
	return fake.Write(t, t.TempDir(), rel, platform, comps, program)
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
	return newInstallOf(t, filepath.Join("..", ".."), replies, flags...)
}

// newInstallOf is newInstall with lgs and its workflows taken from the source
// tree at tree.
func newInstallOf(t *testing.T, tree string, replies fakehost.Replies, flags ...string) *world {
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

	release := w.releaseOf(tree, "1", programs, flags...)

	// TestMain cleared it of every variable that names a place.
	w.env = os.Environ()
	for name, value := range map[string]string{"HOME": root, "PATH": "/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM": "1", "TERM": "xterm-256color",
		"NO_COLOR": "1", "CENTURION_CLAUDE": fakehost.Script(t, root, replies)} {
		w.setenv(name, value)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitconfig"), []byte("[user]\n\tname = t\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.run(root, filepath.Join(root, "lgs-built-1"), "install", "--from-dir", release, "--fresh")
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
	w.linkedProjects()
	return w
}

// linkedProjects makes shop and app, and the links of app.
func (w *world) linkedProjects() {
	t := w.t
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

// The short names run Forma's workflows on an install, which allows them:
// nothing asks to be allowed.
func TestRepairAndCatchUpWithTheRealPrograms(t *testing.T) {
	w := newWorld(t, fakehost.Replies{
		Repair:  map[string][]fakehost.Repair{"create_order": {{Items: []string{"place_order"}, Why: "it places the order"}}},
		CatchUp: []fakehost.CatchUp{{Edits: []fakehost.Edit{{Node: "core.basket", Manifest: map[string]any{"intent": "shows the price with its currency"}}}, Why: "a currency"}},
	})
	if out := w.run(w.repo, w.lgs, "repair"); !strings.Contains(out, "No link is broken in app") {
		t.Fatal(out)
	}
	if out := w.run(w.repo, w.lgs, "catch-up", "app"); !strings.Contains(out, "No pinned link of app is behind") {
		t.Fatal(out)
	}
	rest := [][2]string{{"place_order", "places an order from a cart"}, {"cancel_order", "cancels an order"}, {"list_orders", "lists every order"}}
	for _, x := range []struct{ command, shown, price, done, link string }{
		{"repair", "it places the order", "prices a cart in cents", "1 link repaired.", "core.checkout place_order latest current"},
		{"catch-up", "a currency", "prices a cart, with its currency", "with the fixes", "core.basket price pinned current"},
	} {
		w.expose(x.command, append(slices.Clone(rest), [2]string{"price", x.price})...)
		term := w.start(x.command)
		term.Wait(x.shown)
		if said := flat(term.Text()); strings.Contains(said, "asks to be allowed") {
			t.Fatal(said)
		}
		decide(term, true, "")
		finished(t, term, x.done)
		if got := strings.Join(w.links(), "\n"); !strings.Contains(got, x.link) {
			t.Fatal(got)
		}
	}
	// lgs . in a repository is forma ., and lgs new makes a project of an
	// empty one and starts the intake of the prompt.
	dir := filepath.Join(w.root, "desk")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// What lgs new does not take, forma refuses before anything is made.
	for _, args := range [][]string{
		{"--max-cost", "0.o1", "a desk"}, {"--max-cost", "0.01", "a desk"}, {"--max-cost", "51", "a desk"}, {"--max-cost=", "a desk"},
		{"--max-cost", "inf", "a desk"}, {"--max-cost", "nan", "a desk"}, {"--max-cost", "-1", "a desk"}, {"--max-cost", "0", "a desk"},
		{"--name=", "a desk"}, {"--name"}, {"--list", "a desk"}, {"--file", "note.txt", "a desk"}, {"a", "-", "desk"}, {"- a list", "-"},
	} {
		cmd := w.cmd(dir, w.lgs, append([]string{"new"}, args...)...)
		out, _ := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != ExitUsage {
			t.Error(args, code, string(out))
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		t.Fatal("something was made")
	}
	term := faketerm.Start(t, w.cmd(dir, w.lgs, "new", "--", "- a lending desk"))
	term.Wait("the prompt is in the inbox of project desk")
	term.Wait("q leave")
	term.Send("q")
	term.Exit()
	if said := flat(term.Text()); strings.Contains(said, "asks to be allowed") {
		t.Error(said)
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

// waitLong waits as long as a daemon may take to run a step again.
func (w *world) waitLong(term *faketerm.Terminal, text string) {
	w.t.Helper()
	start := time.Now()
	for !strings.Contains(flat(term.Text()), text) && time.Since(start) < 7*time.Minute {
		time.Sleep(200 * time.Millisecond)
	}
	w.t.Log("finished after", time.Since(start))
}
