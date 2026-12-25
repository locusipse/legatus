//go:build darwin || linux

package handoff

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/standin"
)

// graph is a stand-in forma over a folder of answers: the plan of a node in
// plan-<node>.json, the node itself in node-<node>.json.
type graph struct {
	t     *testing.T
	root  string
	tools Tools
}

func newGraph(t *testing.T) *graph {
	t.Helper()
	root := t.TempDir()
	g := &graph{t: t, root: root, tools: Tools{Forma: filepath.Join(root, "forma"), Home: root}}
	g.write("forma", `#!/bin/sh
case "$1 $2" in
"build-step plan") cat '`+root+`/plan-'$5.json ;;
"build-step unit") echo '{"spec":"# a spec"}' ;;
query*) cat '`+root+`/node-'$4.json 2>/dev/null || echo '{"children":[]}' ;;
*) exit 2 ;;
esac
`)
	return g
}

func (g *graph) write(name, text string) {
	g.t.Helper()
	if err := os.WriteFile(filepath.Join(g.root, name), []byte(text), 0o755); err != nil {
		g.t.Fatal(err)
	}
}

type made struct {
	name, repository string
	waits            []string
}

// plan writes the plan of a node: each unit a wave of its own.
func (g *graph) plan(node string, repositories []string, units ...made) {
	var waves []any
	for _, u := range units {
		waits := u.waits
		if waits == nil {
			waits = []string{}
		}
		waves = append(waves, []any{map[string]any{"unit": u.name, "id": u.name, "repository": u.repository, "waits": waits,
			"evals": []any{map[string]any{"method": "judge"}}}})
	}
	var repos []Repository
	for _, r := range repositories {
		repos = append(repos, Repository{Name: r, From: "forma/build-1"})
	}
	data, err := json.Marshal(map[string]any{"graph": "g", "branch": "forma/build-2", "repositories": repos, "built": []string{}, "waves": append([]any{}, waves...)})
	if err != nil {
		g.t.Fatal(err)
	}
	g.write("plan-"+node+".json", string(data))
}

func (g *graph) make(total float64) (Plan, error) {
	green := Green{Green: true, Graph: "g", Node: &Node{ID: "top", Name: "shelf", Kind: "system"}}
	return g.tools.Make(context.Background(), links.Project{ID: "PRJ-1", Name: "desk"}, green, total)
}

// chain is units u001.. each requiring the one before it.
func chain(n int) []made {
	var units []made
	for i := 1; i <= n; i++ {
		u := made{name: fmt.Sprintf("u%03d", i), repository: "desk"}
		if i > 1 {
			u.waits = []string{fmt.Sprintf("u%03d", i-1)}
		}
		units = append(units, u)
	}
	return units
}

func TestOneUnitAndSeveralRepositories(t *testing.T) {
	g := newGraph(t)
	g.plan("top", []string{"desk"}, made{name: "one", repository: "desk"})
	p, err := g.make(0)
	if err != nil || len(p.Builds) != 1 || p.Units() != 1 || p.Builds[0].Node != "top" || p.Builds[0].MaxUSD != DefaultUSD {
		t.Fatal(err, p)
	}
	// Two turns, of the builder and the judge.
	if e := p.Builds[0].Estimate; e < 0.18 || e > 0.20 {
		t.Error("estimate", e)
	}
	for _, want := range []string{`Hand over "shelf" (system) of project "desk"`, "1 units to build", `Wave 1, "desk": "one"`, "goes on from forma/build-1"} {
		if !strings.Contains(p.Head(), want) {
			t.Error("no", want, "in", p.Head())
		}
	}
	for _, want := range []string{"An estimate, not a price", "at most 10.00 USD in all", "asks once more", "judgment finds are not checked"} {
		if !strings.Contains(p.Tail(), want) {
			t.Error("no", want, "in", p.Tail())
		}
	}
	g.plan("top", []string{"web", "api"}, made{name: "store", repository: "api"}, made{name: "page", repository: "web", waits: []string{"store"}})
	p, err = g.make(0.1)
	if err != nil || p.Builds[0].MaxUSD != 0.1 || !strings.Contains(p.Head(), `Wave 2, "web": "page"`) || !strings.Contains(p.Head(), `"api": new branch forma/build-2`) {
		t.Fatal(err, p.Head())
	}
	if !strings.Contains(p.Tail(), "The estimate is above the limit of build 1") {
		t.Error(p.Tail())
	}
}

func TestMoreUnitsThanOneBuildTakes(t *testing.T) {
	g := newGraph(t)
	all := chain(130)
	g.plan("top", []string{"desk"}, all...)
	for _, end := range []int{60, 120, 130} {
		g.plan(all[end-1].name, []string{"desk"}, all[:end]...)
	}
	p, err := g.make(100)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range p.Builds {
		got = append(got, fmt.Sprintf("%s:%d", b.Node, len(b.Units)))
	}
	if !slices.Equal(got, []string{"u060:60", "u120:60", "top:10"}) {
		t.Fatal(got)
	}
	sum := 0.0
	for _, b := range p.Builds {
		sum += b.MaxUSD
	}
	if sum > 100 || sum < 99 {
		t.Error("limits", sum)
	}
	head, tail := p.Head(), p.Tail()
	if len(head)+len(tail) > maxPage || !strings.Contains(head, "3 builds, one after another") {
		t.Error(len(head), len(tail), head)
	}
}

// A node forma cannot show at once is built in the parts under it.
func TestAPlanTooLargeToShow(t *testing.T) {
	g := newGraph(t)
	g.write("plan-top.json", `{"refused":"too-large","why":"the gate cannot show every command"}`)
	g.write("node-top.json", `{"children":[{"id":"api","name":"api"},{"id":"ask","name":"ask"}]}`)
	g.write("plan-ask.json", `{"refused":"node","why":"has no unit"}`)
	units := chain(70)
	g.plan("api", []string{"desk"}, units...)
	g.plan(units[59].name, []string{"desk"}, units[:60]...)
	g.plan(units[69].name, []string{"desk"}, units...)
	p, err := g.make(0)
	if err != nil || len(p.Builds) != 2 || p.Units() != 70 {
		t.Fatal(err, p.Builds)
	}
	g.write("node-top.json", `{"children":[]}`)
	if _, err := g.make(0); err == nil || !strings.Contains(err.Error(), "nothing under it to build in parts") {
		t.Fatal(err)
	}
}

func TestTheGateSaysWhatIsCut(t *testing.T) {
	g := newGraph(t)
	var units []made
	for i := range 60 {
		units = append(units, made{name: fmt.Sprintf("%s-%02d", strings.Repeat("long", 60), i), repository: "desk"})
	}
	g.plan("top", []string{"desk"}, units...)
	p, err := g.make(0)
	if err != nil || len(p.Head())+len(p.Tail()) > maxPage || !strings.Contains(p.Head(), "more units are not shown") {
		t.Fatal(err, len(p.Head()), len(p.Tail()))
	}
}

// job is a dry run with a forma that writes a folder and the centurion given.
func dryJob(t *testing.T, centurion string) job {
	t.Helper()
	g := newGraph(t)
	g.write("forma", `#!/bin/sh
mkdir -p "$FORMA_HOME/workflows/build"
printf '{"name":"build","grants":[{"capability":"process.exec","limits":{"programs":["%s"]}}]}' "$0" >"$FORMA_HOME/workflows/build/bundle.json"
printf 'local FORMA = "%s"\n' "$0" >"$FORMA_HOME/workflows/build/build.lua"
printf '{"path":"%s","workflows":[{"name":"forma/build"}]}' "$FORMA_HOME/workflows"
`)
	g.write("centurion", centurion)
	return job{Forma: g.tools.Forma, Centurion: filepath.Join(g.root, "centurion"), Self: "/bin/false", Units: 1,
		Answers: standin.Answers{Plan: []byte(`{}`)}}
}

// worker runs the dry run of j in this process and closes its input after
// leave, when that is not nil.
func worker(t *testing.T, j job, leave func()) Tried {
	t.Helper()
	dir, err := os.MkdirTemp("", "lgts-dry-")
	if err != nil {
		t.Fatal(err)
	}
	j.Dir = dir
	data, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	in, alive := io.Pipe()
	go func() {
		_, _ = alive.Write(append(data, '\n'))
		if leave != nil {
			leave()
			alive.Close()
		}
	}()
	defer alive.Close()
	out, w := io.Pipe()
	go func() {
		w.CloseWithError(DryWorker(context.Background(), in, w))
	}()
	var tried Tried
	if err := json.NewDecoder(bufio.NewReader(out)).Decode(&tried); err != nil {
		t.Fatal(err)
	}
	return tried
}

// The test program is also the worker, for a dry run that starts one.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "step" && os.Args[2] == Worker {
		if err := DryWorker(context.Background(), os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Units that do not require each other are built by the nodes that group them,
// not one by one.
func TestIndependentUnitsAreBuiltByTheirSystems(t *testing.T) {
	g := newGraph(t)
	var all []made
	var systems []string
	for _, s := range []string{"aa", "bb", "cc", "dd"} {
		var units []made
		var children []string
		for i := range 16 {
			u := made{name: fmt.Sprintf("%s%02d", s, i), repository: "desk"}
			units = append(units, u)
			g.plan(u.name, []string{"desk"}, u)
			children = append(children, `{"id":"`+u.name+`","name":"`+u.name+`"}`)
		}
		g.plan(s, []string{"desk"}, units...)
		g.write("node-"+s+".json", `{"children":[`+strings.Join(children, ",")+`]}`)
		systems = append(systems, `{"id":"`+s+`","name":"`+s+`"}`)
		all = append(all, units...)
	}
	g.write("node-top.json", `{"children":[`+strings.Join(systems, ",")+`]}`)
	built := func() []string {
		t.Helper()
		p, err := g.make(0)
		if err != nil || p.Units() != 64 {
			t.Fatal(err, p.Units())
		}
		var got []string
		for _, b := range p.Builds {
			got = append(got, fmt.Sprintf("%s:%d", b.Node, len(b.Units)))
		}
		if len(p.Builds) > 1 && !strings.Contains(p.Tail(), "once more before each of them") {
			t.Error(p.Tail())
		}
		return got
	}
	// What is left after one system fits one build of the whole cluster.
	g.plan("top", []string{"desk"}, all...)
	if got := built(); !slices.Equal(got, []string{"aa:16", "top:48"}) {
		t.Fatal(got)
	}
	// A cluster forma cannot show is built system by system.
	g.write("plan-top.json", `{"refused":"too-large","why":"the gate cannot show every command"}`)
	if got := built(); !slices.Equal(got, []string{"aa:16", "bb:16", "cc:16", "dd:16"}) {
		t.Fatal(got)
	}
}

// What a cut list of units names can list them.
func TestACutListNamesACommandThatWorks(t *testing.T) {
	var wave []*Unit
	b := Build{Node: "top", Name: "top"}
	for i := range 60 {
		name := fmt.Sprintf("%s%02d", strings.Repeat("long", 60), i)
		wave = append(wave, &Unit{Name: name, Repository: "desk"})
		b.Units = append(b.Units, name)
	}
	b.waves = [][]*Unit{wave}
	const command = "lgts forma build-step plan"
	p := Plan{Node: Node{ID: "top"}, Builds: []Build{b}, Whole: true}
	if head := p.Head(); !strings.Contains(head, "Cut here") || !strings.Contains(head, command) {
		t.Error(head)
	}
	p.Whole = false
	if head := p.Head(); !strings.Contains(head, "Cut here") || strings.Contains(head, command) {
		t.Error(head)
	}
}

// A worker that is killed removes nothing: what started it does.
func TestAKilledWorkerLeavesNoFolder(t *testing.T) {
	// What it had started goes on writing for a while.
	j := dryJob(t, "#!/bin/sh\nkill -9 $PPID\nfor i in 1 2 3 4 5 6 7 8; do mkdir -p \"$CENTURION_HOME\"; : >\"$CENTURION_HOME/db\"; sleep 0.1; done\n")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	tools := Tools{Forma: j.Forma, Centurion: j.Centurion, Self: self}
	tried := tools.dry(Plan{Graph: "g"}, Build{Node: "n", plan: Answer{}})
	if tried.OK || !strings.Contains(tried.Why, "ended without an answer") {
		t.Fatal(tried)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Error("left:", left, err)
	}
}

func TestADryRunThatFailsSaysWhichPartAndLeavesNothing(t *testing.T) {
	j := dryJob(t, "#!/bin/sh\necho 'error: no such folder' >&2\nexit 1\n")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	empty := func() {
		t.Helper()
		if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
			t.Error("left:", left, err)
		}
	}
	if tried := worker(t, j, nil); tried.OK || !strings.Contains(tried.Why, "loading it in Centurion") || !strings.Contains(tried.Why, "no such folder") {
		t.Error(tried)
	}
	empty()

	// When what started it is gone, it ends and removes its folder.
	started := filepath.Join(filepath.Dir(j.Centurion), "started")
	j.Centurion = filepath.Join(filepath.Dir(j.Centurion), "slow")
	if err := os.WriteFile(j.Centurion, []byte("#!/bin/sh\n: >'"+started+"'\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	tried := worker(t, j, func() {
		for _, err := os.Stat(started); err != nil && time.Since(before) < 10*time.Second; _, err = os.Stat(started) {
			time.Sleep(10 * time.Millisecond)
		}
	})
	if tried.OK || !strings.Contains(tried.Why, "did not end in time") || time.Since(before) > 20*time.Second {
		t.Error(tried, time.Since(before))
	}
	empty()
}

func TestStandInFormaAnswersOnlyABuild(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.json")
	if err := os.WriteFile(file, []byte(`{"plan":{},"units":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"record", "p"}, {"build-step", "new-step", "p"}, {"build-step", "unit", "p", "--unit", "x"}} {
		if err := standin.Step(file, args, io.Discard); err == nil {
			t.Error(args, "was answered")
		}
	}
}
