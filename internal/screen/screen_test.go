//go:build darwin || linux

package screen

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	etui "github.com/locusipse/etui-go"

	"github.com/locusipse/legatus/internal/fakedaemon"
	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/tool"
)

// world is an install whose tools are stand-ins, in a home of its own. Each
// stand-in answers from files of root.
type world struct {
	t    *testing.T
	root string
	s    *Source
}

const formaStand = `#!/bin/sh
[ -f "$ROOT/forma.slow" ] && exec sleep 30
case "$1 $2" in
"project list")
	[ -f "$ROOT/forma.fails" ] && { echo "forma: the home cannot be read" >&2; exit 2; }
	cat "$ROOT/projects.json"
	[ -f "$ROOT/forma.partial" ] && { echo "forma: cannot read the project in /x: broken" >&2; exit 1; }
	exit 0 ;;
*) exit 2 ;;
esac
`

const centurionStand = `#!/bin/sh
echo "$*" >>"$ROOT/centurion.called"
cat "$ROOT/runs.json" 2>/dev/null || { echo "error: no" >&2; exit 1; }
`

func newWorld(t *testing.T) *world {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "lgs") // a socket path is short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	for _, v := range []string{"LEGATUS_HOME", "FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME", "CENTURION_DATABASE"} {
		t.Setenv(v, "")
		os.Unsetenv(v)
	}
	t.Setenv("HOME", root)
	t.Setenv("ROOT", root)
	home := filepath.Join(root, "l")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, root: root}
	w.write("l/bin/forma", formaStand, 0o755)
	w.write("l/bin/centurion", centurionStand, 0o755)
	w.write("l/bin/planar", "#!/bin/sh\n[ \"$*\" = 'map -h' ] && [ ! -f \"$ROOT/nomap\" ]\n", 0o755)
	// A daemon that is started leaves a mark, and serves nothing.
	w.write("l/bin/centuriond", "#!/bin/sh\necho started >>\"$ROOT/started\"\n", 0o755)
	if err := manifest.Write(home, manifest.Manifest{Home: home, Release: "2027.1.0", InstalledAt: "2027-01-02T03:04:05Z",
		Source: "github:o/r", Components: []manifest.Component{{Name: "forma", Version: "0.3.0"}, {Name: "planar", Version: "0.4.0"}}}); err != nil {
		t.Fatal(err)
	}
	c := &run.Client{Home: home, Self: self, Version: "test"}
	// A busy machine does not make the list a slow one.
	was := extraWait
	t.Cleanup(func() { extraWait = was })
	extraWait = time.Minute
	w.s = &Source{Home: home, Self: self, Runs: c.Runs, StartDaemon: c.StartDaemon, Unseen: "unseen", Wait: time.Minute,
		Services: service.Set{Centurion: filepath.Join(home, "centurion"), Viewers: filepath.Join(home, "run")}}
	t.Cleanup(w.s.end)
	w.projects([]map[string]any{project("PRJ-lib", "lib"), project("PRJ-app", "app", "api", "web")})
	return w
}

// What the latest build left to the person is said on its project, and that it
// can go on once all of it is decided.
func TestAProjectWhoseBuildWaits(t *testing.T) {
	w := newWorld(t)
	const open, down = "a-book-is-lost-11111111-22222222", "the-hour-differs-11111111-33333333"
	w.s.Left = func(context.Context, []links.Project) (map[string][]string, error) {
		return map[string][]string{"PRJ-lib": {open, down}}, nil
	}
	record := func(id, name, status string) string {
		return `{"id":"` + id + `","kind":"question","name":"` + name + `","status":"` + status + `","options":["` + links.LeaveDesign + `"],"answer":"` + links.LeaveDesign + `"}`
	}
	query := func(first string) {
		w.write("l/bin/forma", "#!/bin/sh\ncase \"$1 $3 $4\" in\n"+
			"'query status '*) echo '{\"nodes\":["+record("Q-1", open, "")+","+record("Q-2", down, "")+"]}'; exit ;;\n"+
			"'query record Q-1') echo '{\"records\":["+record("Q-1", open, first)+"]}'; exit ;;\n"+
			"'query record Q-2') echo '{\"records\":["+record("Q-2", down, "answered")+"]}'; exit ;;\nesac\n"+
			strings.TrimPrefix(formaStand, "#!/bin/sh\n"), 0o755)
	}
	status := func() string {
		for _, i := range w.items(viewProjects) {
			if i.ID == "PRJ-lib" {
				return i.Status
			}
		}
		return "no line"
	}
	query("open")
	if got := status(); got != "1 to decide" || !strings.Contains(w.detail(viewProjects, "PRJ-lib"), open) {
		t.Error(got, w.detail(viewProjects, "PRJ-lib"))
	}
	query("answered")
	if got := status(); got != "can go on" || !strings.Contains(w.detail(viewProjects, "PRJ-lib"), "b goes on with it") {
		t.Error(got, w.detail(viewProjects, "PRJ-lib"))
	}
}

// repository makes a repository with a commit, and returns its path.
func (w *world) repository(name string) string {
	w.t.Helper()
	dir := filepath.Join(w.root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.git(dir, "init", "-q")
	w.git(dir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "one")
	return dir
}

func (w *world) git(dir string, args ...string) {
	w.t.Helper()
	if _, err := tool.Git(context.Background(), dir, args...); err != nil {
		w.t.Fatal(err)
	}
}

func project(id, name string, repositories ...string) map[string]any {
	list := []map[string]any{}
	for _, r := range repositories {
		list = append(list, map[string]any{"name": r, "path": "/code/" + r})
	}
	return map[string]any{"id": id, "name": name, "folder": "/f/" + id, "repositories": list}
}

func (w *world) write(name, text string, mode os.FileMode) {
	w.t.Helper()
	p := filepath.Join(w.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) json(name string, v any) {
	w.t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		w.t.Fatal(err)
	}
	w.write(name, string(data), 0o644)
}

func (w *world) projects(list []map[string]any) { w.json("projects.json", list) }

// daemon serves the runs, as a daemon of this home does.
func (w *world) daemon() *fakedaemon.Daemon {
	w.t.Helper()
	w.write("l/centurion/data/centurion.db", "", 0o644)
	return fakedaemon.New(w.t, filepath.Join(w.root, "l/centurion/data/centurion.db.sock"))
}

func (w *world) items(view string) []etui.Item {
	w.t.Helper()
	items, err := w.s.Items(context.Background(), view, "")
	if err != nil {
		w.t.Fatal(err)
	}
	return items
}

func (w *world) detail(view, id string) string {
	w.t.Helper()
	text, err := w.s.Detail(context.Background(), view, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return text
}

func titles(items []etui.Item) string {
	var b strings.Builder
	for _, i := range items {
		fmt.Fprintf(&b, "[%s] %s\n", i.Status, i.Title)
	}
	return b.String()
}

func keys(item etui.Item) string {
	var out []string
	for _, a := range item.Actions {
		out = append(out, a.Key)
	}
	return strings.Join(out, "")
}

func (w *world) started() bool {
	_, err := os.Stat(filepath.Join(w.root, "started"))
	return err == nil
}

func TestProjectOfTheDirectoryComesFirst(t *testing.T) {
	w := newWorld(t)
	app := project("PRJ-app", "app", "api", "web")
	app["repositories"].([]map[string]any)[0]["path"] = w.repository("code/api")
	w.projects([]map[string]any{project("PRJ-lib", "lib"), app})
	t.Chdir(filepath.Join(w.root, "code/api"))
	items := w.items(viewProjects)
	want := "[here] \"app\"  \"api\", \"web\"  \"/f/PRJ-app\"\n[] \"lib\"  \"/f/PRJ-lib\"\n"
	if got := titles(items); got != want {
		t.Fatalf("%q", got)
	}
	if keys(items[0]) != "opub" {
		t.Error(keys(items[0]))
	}
	for _, a := range items[0].Actions[1:] {
		if !strings.Contains(a.Confirm, "lgs "+map[string]string{"p": "repair", "u": "catch-up", "b": "build"}[a.Key]+" PRJ-app") {
			t.Error(a.Confirm)
		}
	}
	d := w.detail(viewProjects, "PRJ-app")
	for _, s := range []string{"lgs build <node> PRJ-app", "\"web\"  \"/code/web\"", "current directory"} {
		if !strings.Contains(d, s) {
			t.Errorf("no %q in\n%s", s, d)
		}
	}
}

// The project of the current directory is read from the paths of the list: a
// folder of it, or its repository, also from a linked worktree. Nothing else
// is asked of forma for it.
func TestWhichProjectIsHere(t *testing.T) {
	w := newWorld(t)
	repo := w.repository("code/api")
	w.git(repo, "worktree", "add", "-q", filepath.Join(w.root, "wt"))
	app := project("PRJ-app", "app", "api")
	app["repositories"].([]map[string]any)[0]["path"] = repo
	folder := project("PRJ-folder", "folder")
	folder["folder"] = filepath.Join(w.root, "f/folder")
	w.write("f/folder/graph/x", "", 0o644)
	w.projects([]map[string]any{project("PRJ-lib", "lib"), app, folder})
	w.write("elsewhere/x", "", 0o644)
	for dir, want := range map[string]string{
		"code/api": "PRJ-app", "wt": "PRJ-app", "f/folder/graph": "PRJ-folder", "elsewhere": "PRJ-lib",
	} {
		t.Chdir(filepath.Join(w.root, dir))
		items := w.items(viewProjects)
		if items[0].ID != want || (items[0].Status == "here") != (dir != "elsewhere") {
			t.Errorf("%s: %q", dir, titles(items))
		}
	}
}

// Forma's list takes seconds with many projects. The section does not wait for
// it that long, the read goes on, and a later one shows its answer. What was
// shown before stays meanwhile.
func TestASlowListOfProjectsIsShownLater(t *testing.T) {
	w := newWorld(t)
	held := `[ -f "$ROOT/forma.held" ] && while [ -f "$ROOT/forma.held" ]; do sleep 0.05; done; cat "$ROOT/projects.json"`
	w.write("l/bin/forma", strings.Replace(formaStand, `cat "$ROOT/projects.json"`, held, 1), 0o755)
	w.write("forma.held", "", 0o644)
	w.s.Wait = 0 // as lgs has it

	start := time.Now()
	got := titles(w.items(viewProjects))
	if took := time.Since(start); took > 5*time.Second || got != "[] Still reading the projects: r shows them\n" {
		t.Fatalf("after %v: %q", took, got)
	}
	// later reads until the section no longer says that it is reading.
	later := func() string {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
			if got := titles(w.items(viewProjects)); !strings.Contains(got, "Still reading") {
				return got
			}
		}
		t.Fatal("never read")
		return ""
	}
	w.s.Wait = 200 * time.Millisecond
	if err := os.Remove(filepath.Join(w.root, "forma.held")); err != nil {
		t.Fatal(err)
	}
	if got := later(); !strings.Contains(got, `"lib"`) {
		t.Fatal(got)
	}

	w.write("forma.held", "", 0o644)
	w.projects([]map[string]any{project("PRJ-new", "new")})
	got = titles(w.items(viewProjects))
	if !strings.Contains(got, "r shows the new list") || !strings.Contains(got, `"lib"`) {
		t.Error(got)
	}
	// Each project says so too, because the first line can be out of sight.
	for _, item := range w.items(viewProjects)[1:] {
		if !strings.Contains(item.Status, "old") || !strings.HasPrefix(w.detail(viewProjects, item.ID), "This is as it was last read") {
			t.Errorf("%+v", item)
		}
	}
	if err := os.Remove(filepath.Join(w.root, "forma.held")); err != nil {
		t.Fatal(err)
	}
	if got := later(); !strings.Contains(got, `"new"`) || strings.Contains(got, `"lib"`) || strings.Contains(got, "old") {
		t.Error(got)
	}
}

// A linked worktree of a bare repository belongs to the folder forma records,
// the bare one.
func TestTheProjectOfABareRepositorysWorktreeIsHere(t *testing.T) {
	w := newWorld(t)
	repo := w.repository("code/api")
	bare := filepath.Join(w.root, "bp/.bare")
	w.git(repo, "clone", "-q", "--bare", repo, bare)
	w.git(bare, "worktree", "add", "-q", filepath.Join(w.root, "bp/wt"))
	app := project("PRJ-app", "app", "api")
	app["repositories"].([]map[string]any)[0]["path"] = bare
	w.projects([]map[string]any{project("PRJ-lib", "lib"), app})
	t.Chdir(filepath.Join(w.root, "bp/wt"))
	if items := w.items(viewProjects); items[0].ID != "PRJ-app" || items[0].Status != "here" {
		t.Error(titles(items))
	}
}

// A path is quoted as a name is, so that its words are not the screen's.
func TestPathsAreQuoted(t *testing.T) {
	w := newWorld(t)
	p := project("PRJ-app", "app", "api")
	p["folder"] = "/r It is the project of the current directory."
	p["repositories"].([]map[string]any)[0]["path"] = "/x ID: PRJ-other"
	w.projects([]map[string]any{p})
	item := w.items(viewProjects)[0]
	d := w.detail(viewProjects, item.ID)
	if !strings.Contains(item.Title, `"/r It is`) || !strings.Contains(d, `Folder: "/r It is`) || !strings.Contains(d, `"/x ID: PRJ-other"`) {
		t.Error(item.Title, d)
	}
}

// Names and paths are anyone's: each stays one line, a name in quotes, and an
// ID that could be a flag is given to no command.
func TestHostileText(t *testing.T) {
	w := newWorld(t)
	bad := project("--stop", "x\n\x1b[2J[here] y", "r\nID: PRJ-z")
	bad["folder"] = "/f\nName: forged"
	w.projects([]map[string]any{bad, project("a b;rm", "z")})
	for _, item := range w.items(viewProjects) {
		d := w.detail(viewProjects, item.ID)
		if strings.ContainsAny(item.Title, "\n\x1b") || strings.Contains(d, "\x1b") ||
			strings.Contains(d, "\nID: PRJ-z") || strings.Contains(d, "\nName: forged") {
			t.Errorf("%q\n%q", item.Title, d)
		}
		if len(item.Actions) != 0 || !strings.HasPrefix(item.Title, `"`) {
			t.Error(item.Title, keys(item))
		}
	}
}

func TestProjectsThatCannotBeRead(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*world)
		want string
	}{
		"missing": {func(w *world) { os.Remove(filepath.Join(w.root, "l/bin/forma")) }, "is missing from the install"},
		"fails":   {func(w *world) { w.write("forma.fails", "", 0o644) }, "the home cannot be read"},
		"unknown": {func(w *world) { w.write("projects.json", `{"projects":[]}`, 0o644) }, "unrecognized answer"},
		"null":    {func(w *world) { w.write("projects.json", `null`, 0o644) }, "unrecognized answer"},
		"slow": {func(w *world) {
			was := listWait
			t.Cleanup(func() { listWait = was })
			listWait = 500 * time.Millisecond
			w.write("forma.slow", "", 0o644)
		}, "did not answer in time"},
	} {
		w := newWorld(t)
		c.set(w)
		start := time.Now()
		items := w.items(viewProjects)
		if len(items) != 1 || !strings.Contains(items[0].Title, c.want) || strings.Contains(items[0].Title, "\n") {
			t.Errorf("%s: %q", name, titles(items))
		}
		if time.Since(start) > 4*time.Second {
			t.Error(name, time.Since(start))
		}
		listWait = tool.CommandWait
		// The other sections are what they were.
		if items := w.items(viewInstall); len(items) != 3 {
			t.Error(name, titles(items))
		}
	}
	w := newWorld(t)
	w.write("forma.partial", "", 0o644)
	if got := titles(w.items(viewProjects)); !strings.Contains(got, "cannot read the project") || !strings.Contains(got, `"lib"`) {
		t.Error(got)
	}
	for _, item := range w.items(viewProjects)[1:] {
		if !strings.HasPrefix(w.detail(viewProjects, item.ID), "The list is not whole") {
			t.Errorf("%+v", item)
		}
	}
	// The only project is one forma cannot read: there is one.
	w.projects([]map[string]any{})
	items := w.items(viewProjects)
	if len(items) != 1 || !strings.Contains(items[0].Title, "cannot read the project") {
		t.Error(titles(items))
	}
	w = newWorld(t)
	w.projects([]map[string]any{})
	items = w.items(viewProjects)
	if len(items) != 1 || !strings.Contains(items[0].Title, "lgs .") {
		t.Error(titles(items))
	}
}

func TestWorkWaitingComesFirst(t *testing.T) {
	w := newWorld(t)
	d := w.daemon()
	now := time.Now()
	d.Make("r-old", "", "legatus/repair", `{"projects":["PRJ-app","PRJ-gone"]}`, now.Add(-3*time.Hour))
	d.Make("r-ex", "", "forma/extract", `{"project":"PRJ-lib"}`, now.Add(-time.Minute))
	d.Make("r-other", "", "acme/thing", `{}`, now)
	d.Make("r-new", "", "legatus/onboard", `{"folder":"/code"}`, now)
	d.Make("r-done", "", "legatus/catch-up", `{}`, now)
	d.End("r-done", "completed", "1")
	d.Make("r-child", "r-old", "legatus/repair-propose", `{}`, now)
	d.Open("r-child", fakedaemon.Gate{ID: "g", Kind: "approval", Prompt: "?"})
	items := w.items(viewWork)
	want := "[waiting] legatus repair  \"app\", \"PRJ-gone\"  3h  r-old\n" +
		"[running] legatus onboard  the folder \"/code\"  <1m  r-new\n" +
		"[running] forma extract  \"lib\"  1m  r-ex\n"
	if got := titles(items); got != want {
		t.Fatalf("got\n%s", got)
	}
	if keys(items[0]) != "o" || items[0].Tone != etui.Attention || !strings.Contains(w.detail(viewWork, "r-old"), "lgs follow r-old") {
		t.Error(keys(items[0]), w.detail(viewWork, "r-old"))
	}
	if w.started() || d.Calls("run.start_bundle") != 0 {
		t.Error("something was started")
	}
}

// With no daemon the centurion command reads the runs, and none is started:
// only the runs this home recorded are named.
func TestWorkWithNoDaemon(t *testing.T) {
	w := newWorld(t)
	items := w.items(viewWork)
	if len(items) != 1 || items[0].Title != "Nothing is under way." {
		t.Fatal(titles(items))
	}
	if _, err := os.Stat(filepath.Join(w.root, "centurion.called")); err == nil {
		t.Fatal("centurion was asked for a database that is not there")
	}
	w.write("l/centurion/data/centurion.db", "", 0o644)
	w.json("l/work/a.json", map[string]any{"workflow": "legatus/catch-up", "run_id": "mine"})
	r := func(id, root, status string) map[string]any {
		return map[string]any{"id": id, "root_run_id": root, "status": status, "input": map[string]string{"project": "PRJ-app"},
			"created_at": time.Now().UTC().Format(time.RFC3339Nano)}
	}
	w.json("runs.json", []any{r("mine", "mine", "waiting_user"), r("a", "a", "running"), r("b", "b", "waiting_children"), r("b1", "b", "waiting_user")})
	items = w.items(viewWork)
	got := titles(items)
	want := "[waiting] legatus catch-up  \"app\"  <1m  mine\n[waiting] 2 more unfinished runs, 1 waiting for you: s reads them\n"
	if got != want {
		t.Fatalf("got\n%s", got)
	}
	if keys(items[1]) != "s" || items[1].Actions[0].Confirm == "" {
		t.Error("no action to start the daemon")
	}
	if w.started() {
		t.Error("a daemon was started by looking")
	}
	called, _ := os.ReadFile(filepath.Join(w.root, "centurion.called"))
	if !strings.Contains(string(called), "--daemon never --json run list") {
		t.Error(string(called))
	}
}

func TestWorkThatCannotBeRead(t *testing.T) {
	db := func(w *world) { w.write("l/centurion/data/centurion.db", "", 0o644) }
	for name, c := range map[string]struct {
		set  func(*world)
		want string
	}{
		"no centurion": {func(w *world) { os.Remove(filepath.Join(w.root, "l/bin/centuriond")) }, "is missing from the install"},
		"fails":        {db, "run list failed"},
		"unknown":      {func(w *world) { db(w); w.write("runs.json", `{"runs":1}`, 0o644) }, "lgs does not know"},
		"null":         {func(w *world) { db(w); w.write("runs.json", `null`, 0o644) }, "lgs does not know"},
		"no definitions": {func(w *world) {
			d := w.daemon()
			d.Make("r", "", "legatus/repair", `{}`, time.Now())
			d.Undefined()
		}, "lgs does not know"},
		"old daemon": {func(w *world) { w.daemon().Without("run.list") }, "cannot list runs"},
	} {
		w := newWorld(t)
		c.set(w)
		items := w.items(viewWork)
		if len(items) != 1 || !strings.Contains(items[0].Title, c.want) {
			t.Errorf("%s: %q", name, titles(items))
		}
	}
	// Without forma a run shows the project's ID.
	w := newWorld(t)
	w.daemon().Make("r", "", "legatus/catch-up", `{"project":"PRJ-app"}`, time.Now())
	os.Remove(filepath.Join(w.root, "l/bin/forma"))
	if got := titles(w.items(viewWork)); !strings.Contains(got, `"PRJ-app"`) {
		t.Error(got)
	}
}

// A daemon does not list a retired bundle. Its runs are named from the home's
// records, and counted when they cannot be: none is dropped.
func TestWorkOfABundleThatIsNotListed(t *testing.T) {
	w := newWorld(t)
	d := w.daemon()
	d.Make("mine", "", "legatus/catch-up", `{"project":"PRJ-app"}`, time.Now())
	d.Make("lost", "", "forma/extract", `{}`, time.Now())
	d.Open("lost", fakedaemon.Gate{ID: "g", Kind: "approval", Prompt: "?"})
	d.Retire("legatus/catch-up")
	d.Retire("forma/extract")
	w.json("l/work/a.json", map[string]any{"workflow": "legatus/catch-up", "run_id": "mine"})
	items := w.items(viewWork)
	want := "[waiting] 1 unfinished run of no listed bundle, 1 waiting for you\n[running] legatus catch-up  \"app\"  <1m  mine\n"
	if got := titles(items); got != want {
		t.Fatalf("got\n%s", got)
	}
	if keys(items[0]) != "" || !strings.Contains(w.detail(viewWork, items[0].ID), "lgs centurion run list") {
		t.Error(keys(items[0]), w.detail(viewWork, items[0].ID))
	}
}

func TestServicesAndInstall(t *testing.T) {
	w := newWorld(t)
	if got := titles(w.items(viewServices)); got != "[] No services are running.\n" {
		t.Error(got)
	}
	got := titles(w.items(viewInstall))
	if got != "[] release 2027.1.0\n[] forma 0.3.0\n[] planar 0.4.0\n" {
		t.Error(got)
	}
	if d := w.detail(viewInstall, ":release"); !strings.Contains(d, "lgs check") {
		t.Error(d)
	}
}

// Reading every section makes, changes and removes no file of the home.
func TestLookingWritesNothing(t *testing.T) {
	w := newWorld(t)
	tree := func() string {
		var b strings.Builder
		err := filepath.WalkDir(w.s.Home, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			st, err := d.Info()
			if err != nil {
				return err
			}
			fmt.Fprintln(&b, p, st.Mode(), st.Size(), st.ModTime().UnixNano())
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	for _, database := range []bool{false, true} {
		if database {
			w.write("l/centurion/data/centurion.db", "", 0o644)
			w.write("runs.json", "[]", 0o644)
		}
		before := tree()
		for _, view := range []string{viewProjects, viewWork, viewServices, viewInstall} {
			w.items(view)
		}
		if after := tree(); after != before {
			t.Errorf("before\n%s\nafter\n%s", before, after)
		}
	}
	if w.started() {
		t.Error("a daemon was started")
	}
}

func TestTheMapNeedsAPlanarThatHasIt(t *testing.T) {
	was := probeWait
	t.Cleanup(func() { probeWait = was })
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	for name, c := range map[string]struct{ planar, want string }{
		// What a planar without the command answers, with and without -h.
		"its own help": {"printf 'planar\\n\\n  A work ledger\\n'", errNoMap.Error()},
		"refused":      {"echo 'error: unknown subcommand (got map) [in: planar]' >&2; exit 2", errNoMap.Error()},
		"broken":       {"echo boom >&2; exit 3", "planar cannot show its map: boom"},
		"hangs":        {"exec sleep 30", "did not say in time"},
		"ignores":      {"trap '' TERM INT; sleep 30", "did not say in time"},
	} {
		w := newWorld(t)
		w.write("l/bin/planar", "#!/bin/sh\n"+c.planar+"\n", 0o755)
		// Only one that does not answer is waited for briefly: a busy machine
		// takes a while to start any.
		probeWait = time.Minute
		if c.want == "did not say in time" {
			probeWait = 500 * time.Millisecond
		}
		start := time.Now()
		if err := w.s.openMap(context.Background(), null, null); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Error(name, err)
		}
		if took := time.Since(start); took > 10*time.Second {
			t.Error(name, took)
		}
	}
	w := newWorld(t)
	os.Remove(filepath.Join(w.root, "l/bin/planar"))
	if err := w.s.openMap(context.Background(), null, null); err == nil || !strings.Contains(err.Error(), "planar is missing") {
		t.Error(err)
	}
}

func TestHundredsOfProjectsAndRuns(t *testing.T) {
	w := newWorld(t)
	var list []map[string]any
	d := w.daemon()
	for i := range 500 {
		id := fmt.Sprintf("PRJ-%d", i)
		list = append(list, project(id, "project "+id, "a", "b"))
		d.Make(fmt.Sprintf("r%d", i), "", "forma/extract", `{"project":"`+id+`"}`, time.Now())
	}
	d.Make("child", "r1", "forma/extract-draw", `{}`, time.Now())
	w.projects(list)
	for view, want := range map[string]int{viewProjects: 500, viewWork: 500} {
		start := time.Now()
		items := w.items(view)
		took := time.Since(start)
		start = time.Now()
		for _, item := range items {
			w.detail(view, item.ID)
		}
		t.Logf("%s: %d items in %v, every detail in %v", view, len(items), took, time.Since(start))
		if len(items) != want || took > 3*time.Second {
			t.Error(view, len(items), took)
		}
	}
}
