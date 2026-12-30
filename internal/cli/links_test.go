//go:build darwin || linux

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakedaemon"
	"github.com/locusipse/legatus/internal/faketerm"
)

// linked is stand-ins for forma and centurion, with one project whose link is
// in the state the answer of `forma link list` in root/links.json gives, and
// a stand-in daemon.
type linked struct {
	t    *testing.T
	root string
	d    *fakedaemon.Daemon
}

func (l *linked) write(name, text string, mode os.FileMode) {
	l.t.Helper()
	p := filepath.Join(l.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		l.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		l.t.Fatal(err)
	}
}

// link sets the one link of the project.
func (l *linked) link(follow, state string, behind int) {
	data, err := json.Marshal(map[string]any{"project": "PRJ-app", "links": []any{map[string]any{
		"node": "LIB-1", "node_name": "core.checkout", "other_project": "PRJ-shop", "other_project_name": "shop",
		"item": "EXP-1", "item_names": []string{"create_order"}, "follow": follow,
		"checked": map[string]string{"version": "0.1.0", "commit": strings.Repeat("a", 40)},
		"state":   state, "versions_behind": behind, "versions": []any{}, "uncommitted": false,
	}}})
	if err != nil {
		l.t.Fatal(err)
	}
	l.write("links.json", string(data), 0o644)
}

func newLinked(t *testing.T) *linked {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "lgk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	l := &linked{t: t, root: root}
	l.write(".gitconfig", "[user]\n\tname = t\n\temail = t@example.invalid\n", 0o600)
	for _, d := range []string{"c/data", "app/graph", "shop"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "start"}} {
		for _, project := range []string{"/app", "/shop"} {
			if out, err := exec.Command("git", append([]string{"-C", root + project}, args...)...).CombinedOutput(); err != nil {
				t.Fatal(string(out), err)
			}
		}
	}
	l.write("bin/forma", `#!/bin/sh
case "$1 $2" in
"change apply") [ "$3" = -h ] || exit 2 ;;
"link list") for a; do [ "$a" = -h ] && exit 0; last=$a; done; cat '`+root+`/links-'$last.json 2>/dev/null || cat '`+root+`/links.json' ;;
"project list") echo '[{"id":"PRJ-app","name":"app","folder":"`+root+`/app"},{"id":"PRJ-web","name":"web","folder":"`+root+`/app"},{"id":"PRJ-shop","name":"shop","folder":"`+root+`/shop"}]' ;;
"query `+root+`/app") case "$3" in
	node) echo '{"id":"LIB-1","name":"core.checkout","intent":"checks out"}' ;;
	*) echo '{"evals":[]}' ;;
	esac ;;
"query `+root+`/shop") case "$3" in
	status) echo '{"nodes":[{"id":"LIB-2","name":"core.orders","total":1}]}' ;;
	*) echo '{"evals":[{"kind":"promise","text":"places an order","subject":"place_order"}]}' ;;
	esac ;;
*) echo "no such command: $*" >&2; exit 2 ;;
esac
`, 0o755)
	var list []string
	for _, name := range []string{"legatus/repair", "legatus/catch-up"} {
		list = append(list, `{"name":"`+name+`","entry":"lgs-legatus","problems":[]}`)
	}
	l.write("bin/centurion", `#!/bin/sh
case "$1 $2" in
"workflow list") echo '{"format":"centurion.workflows.v1","folders":[],"workflows":[`+strings.Join(list, ",")+`]}' ;;
"workflow install") ;;
"grant carry") echo 'Usage: centurion grant carry [OPTIONS]' ;;
*) exit 2 ;;
esac
`, 0o755)
	// Never run: the stand-in already listens.
	l.write("bin/centuriond", "#!/bin/sh\nexit 1\n", 0o755)
	l.write("bin/claude", "#!/bin/sh\nexit 1\n", 0o755)
	l.d = fakedaemon.New(t, filepath.Join(root, "c/data/centurion.db.sock"))
	return l
}

func (l *linked) command(args ...string) *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		l.t.Fatal(err)
	}
	cmd := exec.Command(self, args...)
	cmd.Env = []string{commandEnv + "=1", "HOME=" + l.root, "LEGATUS_HOME=" + l.root + "/l", "CENTURION_HOME=" + l.root + "/c",
		"PATH=" + l.root + "/bin:/usr/bin:/bin", "TERM=xterm-256color", "NO_COLOR=1"}
	return cmd
}

// input is what the run id was started with.
func (l *linked) input(id string) (in struct {
	Projects []string          `json:"projects"`
	Project  string            `json:"project"`
	MaxCost  float64           `json:"max_cost_usd"`
	Env      map[string]string `json:"env"`
}) {
	if err := json.Unmarshal([]byte(l.d.Input(id)), &in); err != nil {
		l.t.Fatal(err)
	}
	return in
}

func TestNothingToDoStartsNothing(t *testing.T) {
	l := newLinked(t)
	l.link("pinned", "current", 0)
	for command, want := range map[string]string{"repair": "no link is broken in app; nothing was changed", "catch-up": "no pinned link of app is behind; nothing was changed"} {
		out, err := l.command(command).CombinedOutput()
		if err != nil || !strings.Contains(string(out), want) {
			t.Error(command, err, string(out))
		}
	}
	if n := len(l.d.Runs()); n != 0 {
		t.Error(n, "runs")
	}
}

func TestRepairOnATerminal(t *testing.T) {
	l := newLinked(t)
	l.link("latest", "broken", 0)
	l.d.Script(func(id string) {
		l.d.Open(id, fakedaemon.Gate{ID: "g1", Kind: "approval", Prompt: "Require place_order instead."})
	}, func(run string, _ fakedaemon.Answer) { l.d.End(run, "completed", `{"summary":"1 link repaired."}`) })

	term := faketerm.Start(t, l.command("repair", "--max-cost", "1.5"))
	term.Wait("place_order")
	decide(term, true, "")
	finished(t, term, "1 link repaired.")
	if !strings.Contains(term.Text(), "at most 3 model turns, each at most $1.00 and 5 minutes, and $1.50 in all") {
		t.Error(term.Text())
	}
	in := l.input("run-1")
	if len(in.Projects) != 1 || in.Projects[0] != "PRJ-app" || in.MaxCost != 1.5 || in.Env["LEGATUS_HOME"] != l.root+"/l" {
		t.Errorf("%+v", in)
	}
	// A step has an empty home: it is told where the tools keep their data and
	// who commits, and is given nothing else of the person's.
	// Their grants only allow PATH: it reaches a step through the input.
	if in.Env["PATH"] == "" {
		t.Error("the input holds no PATH")
	}
	if in.Env["FORMA_HOME"] != l.root+"/.forma" || in.Env["PLANAR_HOME"] != l.root+"/.planar" ||
		!strings.Contains(in.Env["LGS_GIT"], `"author_email":"t@example.invalid"`) {
		t.Errorf("%+v", in.Env)
	}
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM"} {
		if _, ok := in.Env[name]; ok {
			t.Error("a step is given", name)
		}
	}
}

// With no identity to commit with, nothing is started and no model is paid for.
func TestNoIdentityStartsNothing(t *testing.T) {
	l := newLinked(t)
	if err := os.Remove(l.root + "/.gitconfig"); err != nil {
		t.Fatal(err)
	}
	l.link("latest", "broken", 0)
	cmd := l.command("repair")
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if exit(err) != ExitFailed || !strings.Contains(string(out), "no identity to commit with") {
		t.Error(err, string(out))
	}
	l.link("pinned", "current", 1)
	cmd = l.command("catch-up")
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1")
	out, err = cmd.CombinedOutput()
	if exit(err) != ExitFailed || !strings.Contains(string(out), "no identity to commit with") {
		t.Error(err, string(out))
	}
	if n := len(l.d.Runs()); n != 0 {
		t.Error(n, "runs")
	}
}

func TestWhatStopsARepairEarly(t *testing.T) {
	l := newLinked(t)
	l.link("latest", "broken", 0)
	cmd := l.command("repair")
	cmd.Env = append(cmd.Env, "CENTURION_CLAUDE="+l.root+"/none")
	out, err := cmd.CombinedOutput()
	if exit(err) != 7 || !strings.Contains(string(out), "Claude Code") {
		t.Error(err, string(out))
	}
	// Changes that are not committed: nothing could be applied.
	l.write("app/graph/note", "x", 0o644)
	out, err = l.command("repair").CombinedOutput()
	if exit(err) != ExitFailed || !strings.Contains(string(out), "not committed") {
		t.Error(err, string(out))
	}
	if n := len(l.d.Runs()); n != 0 {
		t.Error(n, "runs")
	}
}

// A new version that changes nothing used calls no model, so no host is
// needed.
func TestCatchUpWithNoModel(t *testing.T) {
	l := newLinked(t)
	l.link("pinned", "current", 1)
	l.d.Script(func(id string) { l.d.End(id, "completed", `{"summary":"app was brought forward."}`) }, nil)
	cmd := l.command("catch-up")
	cmd.Env = append(cmd.Env, "CENTURION_CLAUDE="+l.root+"/none")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "no model is called") || !strings.Contains(string(out), "app was brought forward.") {
		t.Fatal(err, string(out))
	}
	if in := l.input("run-1"); in.Project != "PRJ-app" || in.MaxCost != 0 || in.Env["PATH"] == "" {
		t.Errorf("%+v", in)
	}
}

// A link that is behind and cannot be moved is not "up to date".
func TestCatchUpThatCannotMoveSaysSo(t *testing.T) {
	l := newLinked(t)
	for name, set := range map[string]func(){
		"uncommitted": func() {
			l.link("pinned", "current", 1)
			data, err := os.ReadFile(filepath.Join(l.root, "links.json"))
			if err != nil {
				t.Fatal(err)
			}
			l.write("links.json", strings.Replace(string(data), `"uncommitted":false`, `"uncommitted":true`, 1), 0o644)
		},
		"unread": func() { l.link("pinned", "unresolved", 0) },
	} {
		set()
		out, err := l.command("catch-up").CombinedOutput()
		if exit(err) != ExitFailed || !strings.Contains(string(out), "nothing can be brought forward now") || strings.Contains(string(out), "is behind; nothing") {
			t.Error(name, err, string(out))
		}
	}
	if n := len(l.d.Runs()); n != 0 {
		t.Error(n, "runs")
	}
}

// Repairs that share a project are one run, or the second is told of the
// first; a joined run keeps its limit.
func TestRepairsThatOverlap(t *testing.T) {
	l := newLinked(t)
	l.link("latest", "broken", 0)
	data, err := os.ReadFile(filepath.Join(l.root, "links.json"))
	if err != nil {
		t.Fatal(err)
	}
	l.write("links-PRJ-web.json", strings.Replace(string(data), "PRJ-app", "PRJ-web", 1), 0o644)
	l.write("links-PRJ-shop.json", `{"project":"PRJ-shop","links":[]}`, 0o644)
	l.d.Script(func(id string) {
		l.d.Open(id, fakedaemon.Gate{ID: "g-" + id, Kind: "approval", Prompt: "?"})
	}, nil)
	start := func(args ...string) (string, int) {
		t.Helper()
		term := faketerm.Start(t, l.command(append([]string{"repair"}, args...)...))
		term.Wait("?")
		term.Send("q")
		code := term.Exit()
		return flat(term.Text()), code
	}
	start("--all")
	out, code := start("PRJ-web", "--max-cost", "0.1")
	if code != ExitOK || !strings.Contains(out, "joining it") || strings.Contains(out, "$0.10") || !strings.Contains(out, "$6.00 in all") || len(l.d.Runs()) != 1 {
		t.Fatal(code, out, l.d.Runs())
	}
	l.d.End("run-1", "cancelled", "")

	start("PRJ-app")
	cmd := l.command("repair", "--all")
	said, err := cmd.CombinedOutput()
	if exit(err) != ExitFailed || !strings.Contains(string(said), "lgs follow run-2") || len(l.d.Runs()) != 2 {
		t.Fatal(err, string(said), l.d.Runs())
	}
}

func TestAListingThatFailsIsNotAnOldCenturion(t *testing.T) {
	l := newLinked(t)
	l.link("latest", "broken", 0)
	for status, want := range map[int]string{1: "config.toml", 2: "lgs update"} {
		l.write("bin/centurion", fmt.Sprintf("#!/bin/sh\necho 'error: a table header is not closed' >&2\nexit %d\n", status), 0o755)
		out, err := l.command("repair").CombinedOutput()
		code := map[int]int{1: 5, 2: 4}[status]
		if exit(err) != code || !strings.Contains(string(out), want) || !strings.Contains(string(out), "not closed") {
			t.Error(status, err, string(out))
		}
	}
}
