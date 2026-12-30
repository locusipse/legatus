//go:build darwin || linux

package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakedaemon"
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
