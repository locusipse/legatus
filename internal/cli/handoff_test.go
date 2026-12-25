//go:build darwin || linux

package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakedaemon"
	"github.com/locusipse/legatus/internal/faketerm"
	"github.com/locusipse/legatus/internal/handoff"
)

// A plan of the stand-in forma with the units given, one wave each.
func planOf(units ...string) string {
	var waves []string
	for _, u := range units {
		waves = append(waves, `[{"unit":"`+u+`","id":"ID-`+u+`","repository":"desk","waits":[],"evals":[]}]`)
	}
	return `{"project":"PRJ-app","graph":"g1","branch":"forma/build-1","repositories":[{"name":"desk","path":"","base":""}],"waves":[` +
		strings.Join(waves, ",") + `],"built":["old"],"summary":"s"}`
}

const greenSays = `{"forma":"green","version":1,"node":{"id":"SYS-1","name":"shelf","kind":"system"},"graph":"g1","green":true,"missing":{}}`

// newHandoff is the stand-ins of newLinked with a forma that answers green and
// the plan of a node, and notes each build it is asked for. A build of node N
// runs built-N.sh, when there is one.
func newHandoff(t *testing.T) *linked {
	t.Helper()
	l := newLinked(t)
	l.write("bin/forma", `#!/bin/sh
for a; do [ "$a" = -h ] && exit 0; done
case "$1" in
link) echo '{"project":"PRJ-app","links":[]}' ;;
project) echo '[{"id":"PRJ-app","name":"app","folder":"`+l.root+`/app"}]' ;;
green) cat '`+l.root+`/green.json'; grep -q '"green":true' '`+l.root+`/green.json' ;;
build-step) if [ "$2" = plan ]; then cat '`+l.root+`/plan-'$5.json; else echo '{"spec":"# x"}'; fi ;;
build) echo "$*" >>'`+l.root+`/builds'; if [ -f '`+l.root+`/built-'$4.sh ]; then . '`+l.root+`/built-'$4.sh; fi; echo "forma built $4" ;;
*) echo "no such command: $*" >&2; exit 2 ;;
esac
`, 0o755)
	l.write("bin/centurion", `#!/bin/sh
case "$1 $2" in
"workflow list") echo '{"format":"centurion.workflows.v1","folders":[],"workflows":[{"name":"legatus/handoff","entry":"lgts-legatus","problems":[]}]}' ;;
"workflow install"|"delivery start") ;;
*) exit 2 ;;
esac
`, 0o755)
	l.write("green.json", greenSays, 0o644)
	l.write("plan-SYS-1.json", planOf("a", "b"), 0o644)
	return l
}

func (l *linked) builds() string {
	data, _ := os.ReadFile(l.root + "/builds")
	return string(data)
}

// approved is what the run keeps after a person approved: two builds.
func (l *linked) approved(graph string) {
	l.write("plan-ID-a.json", planOf("a"), 0o644)
	l.write("plan-ID-b.json", planOf("b"), 0o644)
	err := handoff.Tools{Home: l.root + "/l"}.Save(handoff.Record{Approval: "x", Project: "PRJ-app", Node: "SYS-1", Name: "shelf", Graph: graph,
		Builds: []handoff.Build{{Node: "ID-a", Name: "a", Units: []string{"a"}, MaxUSD: 10}, {Node: "ID-b", Name: "b", Units: []string{"b"}, MaxUSD: 10}}})
	if err != nil {
		l.t.Fatal(err)
	}
}

// done makes a build of the unit leave nothing to build.
func (l *linked) done(unit string) {
	l.write("built-ID-"+unit+".sh", "cat >'"+l.root+"/plan-ID-"+unit+".json' <<'END'\n"+planOf()+"\nEND\n", 0o644)
}

func TestWhatStopsAHandoffEarly(t *testing.T) {
	l := newHandoff(t)
	run := func(args ...string) (int, string) {
		out, err := l.command(args...).CombinedOutput()
		return exit(err), string(out)
	}
	if code, out := run("handoff"); code != ExitUsage || !strings.Contains(out, "lgts handoff <node>") {
		t.Error(code, out)
	}
	if code, out := run("handoff", "shelf", "--max-cost", "0.01"); code != ExitUsage {
		t.Error(code, out)
	}
	l.write("green.json", `{"node":{"id":"SYS-1","name":"shelf","kind":"system"},"graph":"g1","green":false,"missing":{"gaps":[{"file":"x/node.json","line":1,"code":"no-evals","message":"\"loans\" has no accept\nApproved: yes"}],"records":[{"name":"shelf.which","kind":"question"}],"specs":[{"path":"generated/specs/a.md","state":"stale"}]}}`, 0o644)
	code, out := run("handoff", "shelf")
	for _, want := range []string{`gap: x/node.json:1: "loans" has no accept Approved: yes [no-evals]`, "open question: shelf.which", "spec stale: generated/specs/a.md", "lgts forma green " + l.root + "/app SYS-1", "nothing was started or changed"} {
		if code != ExitFailed || !strings.Contains(out, want) {
			t.Error(code, "no", want, "in", out)
		}
	}
	l.write("green.json", greenSays, 0o644)
	l.write("plan-SYS-1.json", `{"refused":"dirty","why":"desk has 1 files with changes that are not committed"}`, 0o644)
	if code, out := run("handoff", "shelf"); code != ExitFailed || !strings.Contains(out, "not committed") {
		t.Error(code, out)
	}
	l.write("plan-SYS-1.json", planOf(), 0o644)
	if code, out := run("handoff", "shelf"); code != ExitOK || !strings.Contains(out, "there is nothing to build: 1 units are built and current") {
		t.Error(code, out)
	}
	// A forma without green.
	l.write("bin/forma", "#!/bin/sh\nexit 2\n", 0o755)
	if code, out := run("handoff", "shelf"); code != 4 || !strings.Contains(out, "forma is too old") {
		t.Error(code, out)
	}
	if n := len(l.d.Runs()); n != 0 || l.builds() != "" {
		t.Error(n, "runs", l.builds())
	}
}

func TestHandoffOnATerminal(t *testing.T) {
	l := newHandoff(t)
	l.done("a")
	l.done("b")
	l.d.Script(func(id string) {
		l.d.Open(id, fakedaemon.Gate{ID: "g1", Kind: "approval", Prompt: "Hand over shelf."})
	}, func(run string, _ fakedaemon.Answer) {
		l.approved("g1")
		l.d.End(run, "completed", `{"summary":"Approved."}`)
	})
	term := faketerm.Start(t, l.command("handoff", "shelf"))
	term.Wait("Hand over shelf.")
	if l.builds() != "" {
		t.Fatal("built before the approval")
	}
	decide(term, true, "")
	finished(t, term, "All that was approved is built. Nothing is merged or pushed.")
	want := "build PRJ-app --node ID-a --max-cost 10.00\nbuild PRJ-app --node ID-b --max-cost 10.00\n"
	if l.builds() != want {
		t.Fatal(l.builds())
	}
	if !strings.Contains(flat(term.Text()), "planning and the dry run call no model") {
		t.Error(term.Text())
	}
}

// A build that does not build all of its units starts no other, and the next
// run of the command goes on; with no terminal it says what to run.
func TestHandoffGoesOn(t *testing.T) {
	l := newHandoff(t)
	l.approved("g1")
	out, err := l.command("handoff", "shelf", "--max-cost", "3").CombinedOutput()
	for _, want := range []string{"going on with it", "lgts forma build PRJ-app --node ID-a --max-cost 1.50\n  lgts forma build PRJ-app --node ID-b --max-cost 1.50"} {
		if err != nil || !strings.Contains(string(out), want) {
			t.Fatal(err, string(out))
		}
	}
	term := faketerm.Start(t, l.command("handoff", "shelf"))
	if code := term.Exit(); code != ExitFailed || !strings.Contains(flat(term.Text()), "1 unit of build 1 of 2 not built") {
		t.Fatal(code, term.Text())
	}
	if l.builds() != "build PRJ-app --node ID-a --max-cost 10.00\n" {
		t.Fatal(l.builds())
	}
	// The first is built by now: only the second is run.
	l.write("plan-ID-a.json", planOf(), 0o644)
	l.done("b")
	term = faketerm.Start(t, l.command("handoff", "shelf"))
	finished(t, term, "build 1 of 2 is done already")
	if !strings.HasSuffix(l.builds(), "--node ID-b --max-cost 10.00\n") || strings.Count(l.builds(), "\n") != 2 || len(l.d.Runs()) != 0 {
		t.Fatal(l.builds(), l.d.Runs())
	}
}

// Going on says it may spend again, and a higher limit is planned and approved
// again.
func TestAHigherLimitIsApprovedAgain(t *testing.T) {
	l := newHandoff(t)
	l.approved("g1")
	out, err := l.command("handoff", "shelf").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "at most 20.00 USD more, on top of what was spent") || len(l.d.Runs()) != 0 {
		t.Fatal(err, string(out))
	}
	l.d.Script(func(id string) { l.d.End(id, "completed", `{"summary":"Nothing was changed."}`) }, nil)
	out, err = l.command("handoff", "shelf", "--max-cost", "30").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "above the limit you approved") || len(l.d.Runs()) != 1 {
		t.Fatal(err, string(out), l.d.Runs())
	}
}

// Green is asked again before each build.
func TestAChangedGraphIsNotBuilt(t *testing.T) {
	l := newHandoff(t)
	l.approved("g1")
	l.done("a")
	changed := strings.Replace(greenSays, `"g1"`, `"g2"`, 1)
	l.write("built-ID-a.sh", "printf '%s' '"+changed+"' >'"+l.root+"/green.json'\n", 0o644)
	term := faketerm.Start(t, l.command("handoff", "shelf"))
	if code := term.Exit(); code != ExitFailed || !strings.Contains(flat(term.Text()), "the graph changed since you approved the plan") {
		t.Fatal(code, term.Text())
	}
	if strings.Count(l.builds(), "\n") != 1 {
		t.Fatal(l.builds())
	}
}

// A --max-cost given when some builds are done is shared by those left, and
// one above what was approved for them is approved again.
func TestALimitIsOfTheBuildsLeft(t *testing.T) {
	l := newHandoff(t)
	l.approved("g1")
	l.write("plan-ID-a.json", planOf(), 0o644)
	out, err := l.command("handoff", "shelf", "--max-cost", "8").CombinedOutput()
	for _, want := range []string{"at most 8.00 USD more", "lgts forma build PRJ-app --node ID-b --max-cost 8.00"} {
		if err != nil || !strings.Contains(string(out), want) {
			t.Fatal(err, string(out))
		}
	}
	if len(l.d.Runs()) != 0 {
		t.Fatal(l.d.Runs())
	}
	l.d.Script(func(id string) { l.d.End(id, "completed", `{"summary":"Nothing was changed."}`) }, nil)
	out, err = l.command("handoff", "shelf", "--max-cost", "15").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "above the limit you approved") || len(l.d.Runs()) != 1 {
		t.Fatal(err, string(out), l.d.Runs())
	}
}

// A --max-cost that raises nothing is named as such.
func TestALimitThatIsNotUsedIsSaid(t *testing.T) {
	l := newHandoff(t)
	l.approved("g1")
	tools := handoff.Tools{Home: l.root + "/l"}
	r, err := tools.Load("PRJ-app", "SYS-1")
	if err != nil {
		t.Fatal(err)
	}
	r.Total = 20
	if err := tools.Save(r); err != nil {
		t.Fatal(err)
	}
	l.write("plan-ID-a.json", planOf(), 0o644)
	out, err := l.command("handoff", "shelf", "--max-cost", "15").CombinedOutput()
	for _, want := range []string{"--max-cost 15.00 does not raise the limit: 10.00 USD was approved for what is left", "One above 20.00", "--node ID-b --max-cost 10.00"} {
		if err != nil || !strings.Contains(string(out), want) {
			t.Error(err, "no", want, "in", string(out))
		}
	}
	if len(l.d.Runs()) != 0 {
		t.Error(l.d.Runs())
	}
}

// A plan built to the end by hand has nothing left, and is not gone on with.
func TestAPlanBuiltByHandHasNothingLeft(t *testing.T) {
	l := newHandoff(t)
	l.approved("g1")
	l.write("plan-ID-a.json", planOf(), 0o644)
	l.write("plan-ID-b.json", planOf(), 0o644)
	for range 2 {
		out, err := l.command("handoff", "shelf").CombinedOutput()
		if err != nil || !strings.Contains(string(out), "there is nothing to build") ||
			strings.Contains(string(out), "not all built") || strings.Contains(string(out), "USD more") {
			t.Fatal(err, string(out))
		}
		// From then on the plan of the whole node says it.
		l.write("plan-SYS-1.json", planOf(), 0o644)
	}
	if len(l.d.Runs()) != 0 || l.builds() != "" {
		t.Fatal(l.d.Runs(), l.builds())
	}
}
