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
	"github.com/locusipse/legatus/internal/faketerm"
	"github.com/locusipse/legatus/internal/onboard"
	"github.com/locusipse/legatus/internal/run"
)

// newFolder is the stand-ins of newLinked with a forma that lists the
// projects in root/projects.json and notes what else it is asked to do, and
// a folder w of two repositories.
func newFolder(t *testing.T) *linked {
	t.Helper()
	l := newLinked(t)
	l.root, _ = filepath.EvalSymlinks(l.root)
	l.write("bin/forma", `#!/bin/sh
for a; do [ "$a" = -h ] && exit 0; done
case "$1 $2" in
"workflows ") mkdir -p "$FORMA_HOME/workflows/extract" && echo '{"schema_version":2}' >"$FORMA_HOME/workflows/extract/bundle.json" ;;
"project list") cat '`+l.root+`/projects.json' ;;
*) echo "$*" >>'`+l.root+`/asked'; echo "forma did: $*" ;;
esac
`, 0o755)
	l.write("bin/centurion", `#!/bin/sh
case "$1 $2" in
"workflow list") echo '{"format":"centurion.workflows.v1","folders":[],"workflows":[{"name":"legatus/onboard","entry":"lgs-legatus","problems":[]}]}' ;;
"workflow install") ;;
"workflow rehearse") echo 'Usage: centurion workflow rehearse [OPTIONS] <folder>' ;;
*) exit 2 ;;
esac
`, 0o755)
	l.write("projects.json", "[]", 0o644)
	for _, dir := range []string{"/w/a", "/w/b"} {
		if out, err := exec.Command("git", "init", "-q", l.root+dir).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	if err := os.MkdirAll(l.root+"/empty", 0o755); err != nil {
		t.Fatal(err)
	}
	return l
}

func (l *linked) in(dir string, args ...string) *exec.Cmd {
	cmd := l.command(args...)
	cmd.Dir = l.root + "/" + dir
	return cmd
}

func (l *linked) asked() string {
	data, _ := os.ReadFile(l.root + "/asked")
	return string(data)
}

// held says that both repositories are in the project shop.
func (l *linked) held() {
	l.write("projects.json", `[{"id":"PRJ-shop","name":"shop","folder":"`+l.root+`/shop","repositories":[{"name":"a","path":"`+
		l.root+`/w/a"},{"name":"b","path":"`+l.root+`/w/b"}]}]`, 0o644)
}

func TestHereInARepositoryIsFormas(t *testing.T) {
	l := newFolder(t)
	out, err := l.in("w/a", ".").CombinedOutput()
	if err != nil || l.asked() != ".\n" || !strings.Contains(string(out), "forma did: .") || strings.Contains(string(out), "holds others") {
		t.Fatal(err, l.asked(), string(out))
	}
	for _, args := range [][]string{{"init", "-q", l.root + "/w"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	out, err = l.in("w", ".").CombinedOutput()
	if err != nil || !strings.Contains(string(out), `repository that holds others ("a", "b")`) || l.asked() != ".\n.\n" {
		t.Fatal(err, l.asked(), string(out))
	}
	if n := len(l.d.Runs()); n != 0 {
		t.Error(n, "runs")
	}
}

func TestHereWithNothing(t *testing.T) {
	l := newFolder(t)
	out, err := l.in("empty", ".").CombinedOutput()
	if exit(err) != ExitFailed || !strings.Contains(string(out), "there is nothing to open") {
		t.Fatal(err, string(out))
	}
	out, err = l.in("w", ".", "--max-cost", "0").CombinedOutput()
	if exit(err) != ExitUsage {
		t.Fatal(err, string(out))
	}
}

func TestEveryRepositoryInAProject(t *testing.T) {
	l := newFolder(t)
	l.held()
	out, err := l.in("w", ".").CombinedOutput()
	if err != nil || !strings.Contains(string(out), `already in a project; no model is called`) || !strings.Contains(string(out), `"shop": "a", "b"`) {
		t.Fatal(err, string(out))
	}
	if len(l.d.Runs()) != 0 || l.asked() != "" {
		t.Error(l.d.Runs(), l.asked())
	}
	// Extractions that were chosen and have not started are still to be done:
	// outside a terminal their commands are said.
	tools := onboard.Tools{Home: l.root + "/l"}
	err = tools.Save(onboard.Record{Folder: l.root + "/w", Asked: "x", Done: true,
		Extract: []onboard.Extraction{{Name: "shop", ID: "PRJ-shop", USD: 2.5, State: onboard.Pending}}})
	if err != nil {
		t.Fatal(err)
	}
	out, err = l.in("w", ".").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "lgs forma extract --max-cost 2.50 PRJ-shop") || l.asked() != "" {
		t.Fatal(err, string(out), l.asked())
	}
	// --max-cost holds them too.
	out, err = l.in("w", ".", "--max-cost", "0.5").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "lgs forma extract --max-cost 0.50 PRJ-shop") ||
		!strings.Contains(string(out), "at most 0.50 USD in all") || l.asked() != "" {
		t.Fatal(err, string(out), l.asked())
	}
}

func TestHereStartsARunAndThenExtracts(t *testing.T) {
	l := newFolder(t)
	tools := onboard.Tools{Home: l.root + "/l"}
	l.d.Script(func(id string) {
		l.d.Open(id, fakedaemon.Gate{ID: "g1", Kind: "approval", Prompt: "2 repositories go into 1 projects."})
	}, func(run string, _ fakedaemon.Answer) {
		// What the step that applies the plan leaves.
		var extract []onboard.Extraction
		for _, name := range []string{"one", "two"} {
			extract = append(extract, onboard.Extraction{Name: name, ID: "PRJ-" + name, USD: 1, State: onboard.Pending})
		}
		if err := tools.Save(onboard.Record{Folder: l.root + "/w", Asked: "y", Applied: 1, Done: true, Extract: extract}); err != nil {
			t.Error(err)
		}
		l.d.End(run, "completed", `{"summary":"1 projects made."}`)
	})
	term := faketerm.Start(t, l.in("w", ".", "--max-cost", "7"))
	term.Wait("2 repositories")
	decide(term, true, "")
	term.Wait("forma did: extract --max-cost 1.00 PRJ-two")
	if code := term.Exit(); code != 0 {
		t.Fatal(code, term.Text())
	}
	if l.asked() != "extract --max-cost 1.00 PRJ-one\nextract --max-cost 1.00 PRJ-two\n" || strings.Contains(strings.ToLower(term.Text()), "workflow") {
		t.Fatal(l.asked(), term.Text())
	}
	var in struct {
		Folder  string            `json:"folder"`
		MaxCost float64           `json:"max_cost_usd"`
		Env     map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(l.d.Input("run-1")), &in); err != nil {
		t.Fatal(err)
	}
	if in.Folder != l.root+"/w" || in.MaxCost != 7 || in.Env["LEGATUS_HOME"] != l.root+"/l" || in.Env["PATH"] == "" {
		t.Errorf("%+v", in)
	}
}

func TestHereWithNoIdentityStartsNothing(t *testing.T) {
	l := newFolder(t)
	if err := os.Remove(l.root + "/.gitconfig"); err != nil {
		t.Fatal(err)
	}
	cmd := l.in("w", ".")
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if exit(err) != ExitFailed || !strings.Contains(string(out), "no identity to commit with") || len(l.d.Runs()) != 0 {
		t.Error(err, string(out), l.d.Runs())
	}
}

// A run that still carries out the plan is joined, also once every repository
// is in a project.
func TestHereJoinsARunThatIsStillAtWork(t *testing.T) {
	l := newFolder(t)
	tools := onboard.Tools{Home: l.root + "/l"}
	record := onboard.Record{Folder: l.root + "/w", Asked: "x"}
	l.d.Script(func(id string) {
		l.d.Open(id, fakedaemon.Gate{ID: "g1", Kind: "approval", Prompt: "2 repositories go into 1 projects."})
	}, func(run string, _ fakedaemon.Answer) {
		record.Done, record.Applied = true, 1
		if err := tools.Save(record); err != nil {
			t.Error(err)
		}
		l.d.End(run, "completed", `{"summary":"1 projects made."}`)
	})
	term := faketerm.Start(t, l.in("w", "."))
	term.Wait("2 repositories")
	// The projects are made and the notes are not all kept.
	l.held()
	if err := tools.Save(record); err != nil {
		t.Fatal(err)
	}
	var out syncBuffer
	second := l.in("w", ".")
	second.Stdout, second.Stderr = &out, &out
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Process.Kill() })
	out.wait(t, "already under way")
	out.wait(t, "lgs centurion gate ")
	decide(term, true, "")
	if code := term.Exit(); code != 0 {
		t.Fatal(code, term.Text())
	}
	if err := second.Wait(); err != nil || len(l.d.Runs()) != 1 {
		t.Fatal(err, l.d.Runs(), out.String())
	}
}

// What is left of a plan and fails again is not said to be done.
func TestARestThatStillFailsIsNotSaidDone(t *testing.T) {
	l := newFolder(t)
	l.held()
	tools := onboard.Tools{Home: l.root + "/l"}
	err := tools.Save(onboard.Record{Folder: l.root + "/w", Asked: "x",
		Plan: onboard.Plan{Links: []onboard.Link{{From: "shop", To: "shop", Judged: "x"}}}})
	if err != nil {
		t.Fatal(err)
	}
	// The stand-in's answer to the query is not one, so the note is not kept.
	out, err := l.in("w", ".").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "still cannot be done:\nNot kept, ") || strings.Contains(string(out), "was done") {
		t.Fatal(err, string(out))
	}
}

func TestTheRunScreenSaysHowManyProjectsAreMade(t *testing.T) {
	step := views[onboardWork].Step
	if got := step("apply-9-300-300-600-3522"); got != "making the projects: 300 of 300 made, 600 of 3522 requirements noted" {
		t.Fatal(got)
	}
	if a, b := step("apply-1"), step("apply-3-71-300-0-0"); a != "making the projects" || b != "making the projects: 71 of 300 made" {
		t.Fatal(a, b)
	}
}

// Without --max-cost, `lgs .` is started with here.max_cost of the settings.
func TestHereIsStartedWithTheSetLimit(t *testing.T) {
	l := newFolder(t)
	l.write("l/config.toml", "[here]\nmax_cost = 4\n", 0o600)
	l.d.Script(func(id string) { l.d.End(id, "completed", `{"summary":"Nothing."}`) }, nil)
	if out, err := l.in("w", ".").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	var in struct {
		MaxCost float64 `json:"max_cost_usd"`
	}
	if err := json.Unmarshal([]byte(l.d.Input("run-1")), &in); err != nil {
		t.Fatal(err)
	}
	if in.MaxCost != 4 {
		t.Errorf("%+v", in)
	}
}

// A step gives forma lgs's planar only where forma's own settings name none:
// planar = "off" there stays off.
func TestAStepLeavesFormasPlanarSetting(t *testing.T) {
	for source, want := range map[string]bool{"default": true, "file": false, "too old": true} {
		t.Run(source, func(t *testing.T) {
			l := newFolder(t)
			list := `echo '{"format":"config.v1","file":"f","settings":[{"name":"planar","value":"off","source":"` + source + `"}]}'`
			if source == "too old" {
				list = "exit 2"
			}
			l.write("bin/forma", `#!/bin/sh
case "$1 $2" in
"config list") `+list+` ;;
"project list") echo "${FORMA_PLANAR-unset}" >>'`+l.root+`/asked'; cat '`+l.root+`/projects.json' ;;
*) exit 2 ;;
esac
`, 0o755)
			l.write("bin/planar", "#!/bin/sh\n", 0o755)
			step := l.command("step", "onboard-read")
			step.Stdin = strings.NewReader(`{"folder":"` + l.root + `/w"}`)
			out, _ := step.CombinedOutput()
			seen, _, _ := strings.Cut(l.asked(), "\n")
			if got := seen == l.root+"/bin/planar"; seen == "" || got != want || !want && seen != "unset" {
				t.Errorf("forma saw %q: %s", seen, out)
			}
		})
	}
}

// A Forma that writes its workflows in the earlier form is refused before a
// model is paid for a proposal whose extraction could not run.
func TestAFormaWithTheEarlierWorkflowsIsRefused(t *testing.T) {
	l := newFolder(t)
	data, err := os.ReadFile(l.root + "/bin/forma")
	if err != nil {
		t.Fatal(err)
	}
	l.write("bin/forma", strings.Replace(string(data), `"schema_version":2`, `"schema_version":1`, 1), 0o755)
	out, err := l.in("w", ".").CombinedOutput()
	if exit(err) != run.ExitOld || !strings.Contains(string(out), "forma is too old") || !strings.Contains(string(out), "lgs update") || len(l.d.Runs()) != 0 {
		t.Fatal(exit(err), string(out), l.d.Runs())
	}
}

// A run that is open is joined whatever Forma writes: nothing new is paid.
func TestAnOpenOnboardingIsJoinedWithAnEarlierForma(t *testing.T) {
	l := newFolder(t)
	term := faketerm.Start(t, l.in("w", "."))
	term.Wait("q leave")
	term.Send("q")
	term.Exit()
	data, err := os.ReadFile(l.root + "/bin/forma")
	if err != nil {
		t.Fatal(err)
	}
	l.write("bin/forma", strings.Replace(string(data), `"schema_version":2`, `"schema_version":1`, 1), 0o755)
	term = faketerm.Start(t, l.in("w", "."))
	term.Wait("q leave")
	term.Send("q")
	term.Exit()
	if strings.Contains(term.Text(), "forma is too old") || len(l.d.Runs()) != 1 {
		t.Fatal(term.Text(), l.d.Runs())
	}
}
