//go:build darwin || linux

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/onboard"
)

// newFolder is the stand-ins of newLinked with a forma that lists the
// projects in root/projects.json and notes what else it is asked to do, and
// a folder w of two repositories.
func newFolder(t *testing.T) *linked {
	t.Helper()
	l := newLinked(t)
	l.root, _ = filepath.EvalSymlinks(l.root)
	l.write("bin/forma", `#!/bin/sh
for a; do [ "$a" = -h ] && { echo "Usage: forma $1 $2 [flags]" >&2; exit 0; }; done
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
"grant carry") echo 'Usage: centurion grant carry [OPTIONS]' ;;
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

// Forma does not read what lgs kept of a plan that was approved under an
// earlier lgs: the extractions chosen there and not started are still started,
// and then Forma is run.
func TestAnEarlierPlanIsNotLost(t *testing.T) {
	l := newFolder(t)
	l.held()
	out, err := l.in("w", ".").CombinedOutput()
	if err != nil || l.asked() != "project onboard\n" {
		t.Fatal(err, l.asked(), string(out))
	}
	tools := onboard.Tools{Home: l.root + "/l"}
	err = tools.Save(onboard.Record{Folder: l.root + "/w", Asked: "x", Done: true,
		Extract: []onboard.Extraction{{Name: "shop", ID: "PRJ-shop", USD: 2.5, State: onboard.Pending}}})
	if err != nil {
		t.Fatal(err)
	}
	// Outside a terminal their commands are said.
	out, err = l.in("w", ".").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "lgs forma extract --max-cost 2.50 PRJ-shop") ||
		l.asked() != "project onboard\nproject onboard\n" {
		t.Fatal(err, string(out), l.asked())
	}
	// --max-cost holds them too.
	out, err = l.in("w", ".", "--max-cost", "0.5").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "lgs forma extract --max-cost 0.50 PRJ-shop") ||
		!strings.Contains(string(out), "at most 0.50 USD in all") || !strings.HasSuffix(l.asked(), "project onboard --max-cost 0.5\n") {
		t.Fatal(err, string(out), l.asked())
	}
}

// otherCase is name in capitals, where the disk takes it for the same folder.
func otherCase(dir, name string) (string, bool) {
	upper := strings.ToUpper(name)
	a, errA := os.Stat(filepath.Join(dir, name))
	b, errB := os.Stat(filepath.Join(dir, upper))
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return name, false
	}
	return upper, true
}

// A plan is found however the folder is written: on a disk that ignores letter
// case, the text of its path can differ.
func TestAPlanIsFoundByTheFolderAndNotItsSpelling(t *testing.T) {
	l := newFolder(t)
	other, ok := otherCase(l.root, "w")
	if !ok {
		t.Skip("this disk tells letter case apart")
	}
	l.held()
	tools := onboard.Tools{Home: l.root + "/l"}
	for _, spelled := range [][2]string{{"w", other}, {other, "w"}} {
		err := tools.Save(onboard.Record{Folder: l.root + "/" + spelled[0], Asked: "x", Done: true,
			Extract: []onboard.Extraction{{Name: "shop", ID: "PRJ-shop", USD: 2.5, State: onboard.Pending}}})
		if err != nil {
			t.Fatal(err)
		}
		// A record with nothing left, of the same folder as typed, hides nothing.
		if err := tools.Save(onboard.Record{Folder: l.root + "/" + spelled[1], Asked: "y", Done: true}); err != nil {
			t.Fatal(err)
		}
		out, err := l.in(".", ".", spelled[1]).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "lgs forma extract --max-cost 2.50 PRJ-shop") {
			t.Fatal(spelled, err, string(out))
		}
		if err := os.RemoveAll(l.root + "/l/work/onboard"); err != nil {
			t.Fatal(err)
		}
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
