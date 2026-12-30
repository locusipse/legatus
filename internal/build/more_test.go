//go:build darwin || linux

package build

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/folders"
	"github.com/locusipse/legatus/internal/standin"
)

// waiting adds a unit whose eval writes a mark, and waits.
func (b *bench) waiting(mark string, seconds string) tried {
	b.t.Helper()
	script := filepath.Join(b.root, "wait.sh")
	text := "test ! -e here || exit 1\ntouch here\necho x >>'" + mark + "'\nsleep " + seconds + "\necho end >>'" + mark + "'\n"
	if err := os.WriteFile(script, []byte(text), 0o600); err != nil {
		b.t.Fatal(err)
	}
	b.add("shelf", command("LIB-shelf:invariant:1", "sh "+script), command("LIB-shelf:invariant:2", "sh "+script))
	b.plan("shelf")
	worktree := b.step("prepare", "shelf")["worktree"].(string)
	if err := os.WriteFile(filepath.Join(worktree, "shelf.txt"), []byte("s\n"), 0o644); err != nil {
		b.t.Fatal(err)
	}
	taken := b.step("take", "shelf")
	return tried{b, "shelf", map[string]any{"base": taken["base"], "tree": taken["tree"]}}
}

// appeared waits until the file is there and written to: the shell that makes it
// opens it before it writes.
func appeared(t *testing.T, path string) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if info, err := os.Stat(path); err == nil && info.Size() > 0 {
			return
		} else if time.Now().After(end) {
			t.Fatal("never there:", path)
		}
	}
}

// Each command runs in a worktree of its own, also when two checks of a unit
// run at once; and tidying waits for a step that still runs commands.
func TestChecksAtOnceAndTidying(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	mark := filepath.Join(b.root, "mark")
	work := b.waiting(mark, "2")
	done := make(chan map[string]any, 2)
	for range 2 {
		go func() {
			answer, err := b.call("check", map[string]any{"project": "PRJ-app", "unit": "shelf", "graph": b.graph, "branch": b.branch,
				"base": work.outcomes["base"], "tree": work.outcomes["tree"]})
			if err != nil {
				t.Error(err)
			}
			done <- answer
		}()
	}
	appeared(t, mark)
	if !b.tools.Left("PRJ-app") {
		t.Fatal("a build with worktrees is not seen")
	}
	if err := b.tools.Tidy(context.Background(), "PRJ-app"); err != nil {
		t.Fatal(err)
	}
	said, err := os.ReadFile(mark)
	if err != nil || strings.Count(string(said), "end") != 4 {
		t.Fatalf("tidied while commands ran: %q %v", said, err)
	}
	for range 2 {
		answer := <-done
		for _, r := range answer["results"].([]any) {
			if r.(map[string]any)["status"] != StatusPass {
				t.Fatal(answer)
			}
		}
	}
	if b.tools.Left("PRJ-app") || strings.Count(gitIn(t, b.code, "worktree", "list"), "\n") != 0 {
		t.Fatal("something is left:", gitIn(t, b.code, "worktree", "list"))
	}
}

func TestAStepThatIsStoppedStartsNoFurtherCommand(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	mark := filepath.Join(b.root, "mark")
	work := b.waiting(mark, "600")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	ended := make(chan error, 1)
	input := fmt.Sprintf(`{"project":"PRJ-app","unit":"shelf","graph":%q,"branch":%q,"base":%q,"tree":%q}`,
		b.graph, b.branch, work.outcomes["base"], work.outcomes["tree"])
	before := time.Now()
	go func() {
		x := &step{t: b.tools, ctx: ctx}
		ended <- b.tools.Step(x.ctx, "build-check", strings.NewReader(input), io.Discard)
	}()
	appeared(t, mark)
	stop()
	<-ended
	said, err := os.ReadFile(mark)
	if err != nil || string(said) != "x\n" || time.Since(before) > 5*time.Minute {
		t.Fatalf("%q %v", said, err)
	}
}

func TestACommitIsMadeAsThePersonDoesInTheRepository(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	gitIn(t, b.code, "config", "user.name", "Own Name")
	b.plan("model")
	b.built("model", map[string]string{"model.txt": "model\n"}, `[]`)
	if got := gitIn(t, b.code, "log", "-1", "--format=%an <%ae> %cn", b.branch); got != "Own Name <test@example.invalid> Own Name" {
		t.Fatal(got)
	}
}

// A run has a fixed number of child runs: more units than that are put
// together, and all are built once, each after what it requires.
func TestMoreUnitsThanARunHasChildren(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		units, chained, stages, children int
	}{
		"as many as children": {48, 0, 1, 48},
		"independent":         {130, 0, 1, 48},
		"a chain":             {130, 130, 44, 44},
	} {
		var all []*Unit
		for i := range c.units {
			u := &Unit{Unit: fmt.Sprintf("u%03d", i), Repository: "desk"}
			if i > 0 && i < c.chained {
				u.Waits = []string{all[i-1].Unit}
			}
			all = append(all, u)
		}
		x := &step{}
		stages := x.stages(Waves(all))
		var built []string
		children := 0
		for _, stage := range stages {
			children += len(stage)
			for _, batch := range stage {
				for _, u := range batch {
					for _, w := range u.Waits {
						if !slices.Contains(built, w) {
							t.Errorf("%s: %s before %s", name, u.Unit, w)
						}
					}
					built = append(built, u.Unit)
				}
			}
		}
		if len(built) != c.units || len(stages) != c.stages || children != c.children {
			t.Errorf("%s: %d units, %d stages, %d children", name, len(built), len(stages), children)
		}
	}
}

// rehearsalIn is an install as a rehearsal needs it, with the centurion given.
const rehearsalDigests = `{"format":"centurion.workflow-digests.v1","workflows":[{"name":"legatus/build","version":10,"content_sha256":"fb42b2fa394e08a94095e08ab1405d8fe86e975b5a82988c84c9b6865c2e67ff","children_sha256":"76501aa8c3f0f203e85fdb561550f30a165b127e53b31b4c702e2b2288eae455","missing":[]}]}`

func rehearsalIn(t *testing.T, centurion string) Tools {
	t.Helper()
	path := filepath.Join(t.TempDir(), "centurion")
	// Every one says the digest of the build's copy.
	centurion = strings.Replace(centurion, "#!/bin/sh\n", "#!/bin/sh\n"+
		"case \"$*\" in *\" workflow digest \"*) echo '"+rehearsalDigests+"'; exit 0 ;; esac\n", 1)
	if err := os.WriteFile(path, []byte(centurion), 0o755); err != nil {
		t.Fatal(err)
	}
	workflows, err := filepath.Abs("../../workflows")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	listed := folders.Path(home, "legatus")
	if err := os.MkdirAll(filepath.Dir(listed), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(workflows, listed); err != nil {
		t.Fatal(err)
	}
	return Tools{Centurion: path, Self: "/bin/false", Home: home}
}

// worker runs a rehearsal in this process and closes its input after leave,
// when that is not nil.
func worker(t *testing.T, tools Tools, leave func()) Rehearsed {
	t.Helper()
	data, err := json.Marshal(job{})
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
	var out strings.Builder
	if err := tools.RehearsalWorker(context.Background(), in, &out); err != nil {
		t.Fatal(err)
	}
	var tried Rehearsed
	if err := json.Unmarshal([]byte(out.String()), &tried); err != nil {
		t.Fatal(err)
	}
	return tried
}

func leftIn(t *testing.T, dir string) {
	t.Helper()
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Error("left:", left, err)
	}
}

// A worker that is killed removes nothing: what started it does.
func TestAKilledWorkerLeavesNoFolder(t *testing.T) {
	// What it had started goes on writing for a while.
	tools := rehearsalIn(t, "#!/bin/sh\nkill -9 $PPID\nfor i in 1 2 3 4 5 6 7 8; do mkdir -p \"$CENTURION_HOME\"; : >\"$CENTURION_HOME/db\"; sleep 0.1; done\n")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tools.Self = self
	t.Setenv(workerSelf, self)
	t.Setenv(workerHome, tools.Home)
	t.Setenv(workerCenturion, tools.Centurion)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	tried := tools.rehearse(context.Background(), stepInput{Plan: `{}`})
	if tried.OK || !strings.Contains(tried.Why, "ended without an answer") {
		t.Fatal(tried)
	}
	leftIn(t, tmp)
}

func TestARehearsalThatFailsSaysWhichPartAndLeavesNothing(t *testing.T) {
	tools := rehearsalIn(t, "#!/bin/sh\necho 'error: no such folder' >&2\nexit 1\n")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	if tried := worker(t, tools, nil); tried.OK || !strings.Contains(tried.Why, "loading the build in Centurion") || !strings.Contains(tried.Why, "no such folder") {
		t.Error(tried)
	}
	leftIn(t, tmp)

	// When what started it is gone, it ends and removes its folder.
	started := filepath.Join(filepath.Dir(tools.Centurion), "started")
	if err := os.WriteFile(tools.Centurion, []byte("#!/bin/sh\n: >'"+started+"'\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// What made the folder it works in is gone too, so that one is removed.
	outer := filepath.Join(tmp, rehearsalPrefix+"of-a-parent")
	if err := os.Mkdir(outer, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", outer)
	before := time.Now()
	tried := worker(t, tools, func() {
		for _, err := os.Stat(started); err != nil && time.Since(before) < 10*time.Second; _, err = os.Stat(started) {
			time.Sleep(10 * time.Millisecond)
		}
	})
	if tried.OK || !strings.Contains(tried.Why, "did not end in time") || time.Since(before) > 5*time.Minute {
		t.Error(tried, time.Since(before))
	}
	leftIn(t, tmp)
}

func TestTheStandInAnswersTheStepsOfABuildAlone(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"record", "p"}, {"step", "new-step"}, {"step"}} {
		if err := standin.Step("plan.json", args, strings.NewReader(`{}`), io.Discard); err == nil {
			t.Error(args, "was answered")
		}
	}
}

// The sizes of a partial, sparse clone are read without fetching what it
// lacks: nothing is written in it, and its remote is not needed.
func TestSizesOfAPartialCloneAreReadWithoutFetching(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(args, string(out))
		}
		return string(out)
	}
	remote, clone := filepath.Join(root, "remote"), filepath.Join(root, "clone")
	for name, text := range map[string]string{"here.txt": "here", "far/away.txt": "not on this machine"} {
		file := filepath.Join(remote, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", remote)
	git("-C", remote, "config", "uploadpack.allowFilter", "true")
	git("-C", remote, "add", "--all")
	git("-C", remote, "commit", "-q", "-m", "files")
	git("clone", "-q", "--filter=blob:none", "--sparse", "file://"+remote, clone)
	held := git("-C", clone, "count-objects", "-v")

	check := func() {
		t.Helper()
		size, err := files(context.Background(), clone, "HEAD", "")
		// Both names, and the one file that is here.
		if err != nil || size != [2]int{len("here.txt") + len("far/away.txt") + 6, len("here")} {
			t.Fatal(size, err)
		}
		if now := git("-C", clone, "count-objects", "-v"); now != held || strings.TrimSpace(now) == "" {
			t.Fatal("objects were fetched:", held, now)
		}
	}
	check()
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	check()
}
