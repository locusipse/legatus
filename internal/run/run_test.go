package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	etui "github.com/locusipse/etui-go"

	"github.com/locusipse/legatus/internal/fakedaemon"
)

// fixture is a PATH with shell stand-ins for the programs and a stand-in
// daemon, all in a temporary home with a short path.
type fixture struct {
	t    *testing.T
	root string
	c    *Client
	d    *fakedaemon.Daemon
	mu   sync.Mutex
	said []string
}

const listing = `{"format":"centurion.workflows.v1","folders":[],"workflows":[
 {"name":"legatus/repair","entry":"lgs-legatus","problems":[]},
 {"name":"legatus/part","entry":"lgs-legatus","problems":[]},
 {"name":"legatus/bad","entry":"lgs-legatus","problems":["its manifest does not parse"]},
 {"name":"other/x","entry":"other","problems":[]},
 {"name":"forma/queue","entry":"lgs-forma","problems":[]}]}`

func (f *fixture) program(name, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, "bin", name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "lgr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	f := &fixture{t: t, root: root}
	for _, d := range []string{"bin", "c/data"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "listing.json"), []byte(listing), 0o644); err != nil {
		t.Fatal(err)
	}
	f.program("centurion", `case "$1 $2" in
"workflow list") cat '`+root+`/listing.json' ;;
"version ") ;;
*) echo "$*" >>'`+root+`/calls' ;;
esac`)
	f.program("centuriond", "exit 1")
	f.program("claude", "exit 0")
	f.program("forma", `[ "$1" = link ]`)
	t.Setenv("HOME", root)
	t.Setenv("CENTURION_HOME", filepath.Join(root, "c"))
	for _, v := range []string{"CENTURION_DATABASE", "CENTURION_CLAUDE", "CENTURION_CODEX"} {
		t.Setenv(v, "")
	}
	t.Setenv("PATH", filepath.Join(root, "bin")+":/usr/bin:/bin")
	f.d = fakedaemon.New(t, filepath.Join(root, "c/data/centurion.db.sock"))
	f.c = &Client{Home: filepath.Join(root, "l"), Self: os.Args[0], Version: "test", Say: func(format string, a ...any) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.said = append(f.said, fmt.Sprintf(format, a...))
	}}
	return f
}

var work = Request{
	Workflow: "legatus/repair", Work: "p1", Input: map[string]string{"project": "p1"},
	Needs: []Need{{Tool: "forma", Args: []string{"link", "check"}}}, Hosts: []string{"claude"},
}

// begin starts req or joins the run doing it, without following it.
func (f *fixture) begin(req Request) string {
	f.t.Helper()
	d, err := f.c.daemon()
	if err != nil {
		f.t.Error(err)
		return ""
	}
	dc, err := d.connect(f.t.Context())
	if err != nil {
		f.t.Error(err)
		return ""
	}
	defer dc.Close()
	id, err := f.c.begin(f.t.Context(), d, dc, "centurion", []string{req.Workflow, "legatus/part"}, req)
	if err != nil {
		f.t.Error(err)
	}
	return id
}

func TestWhatCanBeKnownEarlyStopsBeforeAnything(t *testing.T) {
	quick := startWait
	startWait = 300 * time.Millisecond
	t.Cleanup(func() { startWait = quick })
	for _, tc := range []struct {
		name  string
		spoil func(f *fixture, req *Request)
		code  int
		says  string
	}{
		{"a tool is missing", func(_ *fixture, r *Request) { r.Needs = []Need{{Tool: "planar"}} }, ExitNoTool, "not installed"},
		{"a tool is too old", func(f *fixture, _ *Request) { f.program("forma", "exit 2") }, ExitOld, "too old"},
		{"no agent host", func(_ *fixture, r *Request) { r.Hosts = []string{"codex"} }, ExitNoHost, "Codex (codex) was not found"},
		{"no listing", func(f *fixture, _ *Request) { f.program("centurion", "exit 2") }, ExitOld, "lgs update"},
		{"not listed", func(_ *fixture, r *Request) { r.Workflow = "legatus/none" }, ExitNotListed, "lgs install"},
		{"a problem", func(_ *fixture, r *Request) { r.Workflow = "legatus/bad" }, ExitNotListed, "does not parse"},
		{"no daemon", func(f *fixture, _ *Request) { f.d.Down() }, ExitNoDaemon, "did not answer"},
		{"an old daemon", func(f *fixture, _ *Request) { f.d.Without("centurion.run.get") }, ExitOld, "too old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			req := work
			tc.spoil(f, &req)
			err := f.c.Start(t.Context(), req)
			wantCode(t, err, tc.code)
			if !strings.Contains(err.Error(), tc.says) {
				t.Errorf("%v, want %q", err, tc.says)
			}
			if _, err := os.Stat(filepath.Join(f.root, "calls")); err == nil {
				t.Error("something was installed")
			}
			if _, err := os.Stat(f.c.Home); err == nil {
				t.Error("something was recorded")
			}
			if len(f.d.Runs()) > 0 {
				t.Error("a run was started")
			}
		})
	}
}

func TestASecondStartJoins(t *testing.T) {
	f := newFixture(t)
	ids := make([]string, 4)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() { ids[i] = f.begin(work) })
	}
	wg.Wait()
	if len(f.d.Runs()) != 1 || slices.ContainsFunc(ids, func(id string) bool { return id != "run-1" }) || len(f.said) != 3 {
		t.Fatal(ids, f.d.Runs(), f.said)
	}
	calls, err := os.ReadFile(filepath.Join(f.root, "calls"))
	if err != nil || string(calls) != "workflow install legatus/repair\nworkflow install legatus/part\n" {
		t.Fatalf("%q %v", calls, err)
	}
	other := work
	other.Work = "p2"
	if f.begin(other) != "run-2" {
		t.Fatal("other work was joined")
	}
	f.d.End("run-1", "completed", "null")
	if f.begin(work) != "run-3" {
		t.Fatal("an ended run was joined")
	}
}

func TestStartFollowsToTheEnd(t *testing.T) {
	f := newFixture(t)
	f.d.OnStart = func(id string) { f.d.End(id, "completed", `"Repaired."`) }
	var out strings.Builder
	f.c.In, f.c.Out = strings.NewReader(""), &out
	if err := f.c.Start(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasPrefix(got, "run run-1\n") || !strings.Contains(got, "Repaired.") {
		t.Fatal(got)
	}
	// Legatus's workflows are told the program they run and the folder they
	// run it in, as both resolve: that is what Centurion compares.
	self, err := filepath.EvalSymlinks(f.c.Self)
	if err != nil {
		t.Fatal(err)
	}
	work, err := filepath.EvalSymlinks(filepath.Join(f.c.Home, "work"))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.d.Input("run-1"); got != fmt.Sprintf(`{"lgs":%q,"project":"p1","work":%q}`, self, work) {
		t.Fatal(got)
	}
}

// Another tool's workflow is given its input as it is.
func TestAnotherToolsInputIsLeftAsItIs(t *testing.T) {
	f := newFixture(t)
	f.d.OnStart = func(id string) { f.d.End(id, "completed", `"Done."`) }
	f.c.In, f.c.Out = strings.NewReader(""), io.Discard
	req := work
	req.Workflow = "forma/queue"
	if err := f.c.Start(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if got := f.d.Input("run-1"); got != `{"project":"p1"}` {
		t.Fatal(got)
	}
}

// reader collects a source's events over as many streams as it takes.
type reader struct {
	t    *testing.T
	src  *source
	seq  uint64
	st   etui.Stream
	seen []etui.Event
}

func (r *reader) until(ok func(etui.Event) bool) etui.Event {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(r.t.Context(), 20*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		if r.st == nil {
			st, err := r.src.Follow(ctx, r.seq)
			if err != nil {
				time.Sleep(20 * time.Millisecond)
				continue
			}
			r.st = st
		}
		e, err := r.st.Next(ctx)
		if err != nil {
			r.st.Close()
			r.st = nil
			continue
		}
		if e.Seq != r.seq+1 {
			r.t.Fatalf("event %d after %d", e.Seq, r.seq)
		}
		r.seq, r.seen = e.Seq, append(r.seen, e)
		if ok(e) {
			return e
		}
	}
	r.t.Fatalf("no such event in %+v", r.seen)
	return etui.Event{}
}

func (r *reader) prompt(id string) *etui.Prompt {
	r.t.Helper()
	return r.until(func(e etui.Event) bool { return e.Prompt != nil && e.Prompt.ID == id }).Prompt
}

func TestFollowingMissesAndRepeatsNothing(t *testing.T) {
	f := newFixture(t)
	id := f.begin(work)
	d, err := f.c.daemon()
	if err != nil {
		t.Fatal(err)
	}
	view := View{Step: func(key string) string {
		if name, ok := strings.CutPrefix(key, "say "); ok {
			return name
		}
		return ""
	}}
	r := &reader{t: t, src: newSource(d, id, view)}
	step := func(name string) {
		t.Helper()
		r.until(func(e etui.Event) bool { return e.Step == name })
	}
	f.d.Step(id, "say one")
	step("one")
	if f.d.Holds() != 1 {
		t.Error("the daemon is not held")
	}
	// A dropped connection, with events while it is down.
	f.d.Drop()
	f.d.Step(id, "say two")
	f.d.Step(id, "say three")
	step("three")
	// A restarted daemon, and a child run with its own sequences.
	f.d.Down()
	f.d.Add("child", id)
	f.d.Step("child", "say four")
	if err := f.d.Up(); err != nil {
		t.Fatal(err)
	}
	step("four")
	f.d.Step("child", "say five")
	step("five")
	var steps []string
	for _, e := range r.seen {
		if e.Step != "" {
			steps = append(steps, e.Step)
		}
	}
	if strings.Join(steps, " ") != "one two three four five" {
		t.Fatal(steps)
	}

	// A kind nobody knows is an approval; a lost reply is sent again.
	f.d.Open("child", fakedaemon.Gate{ID: "g1", Kind: "novel", Prompt: "May I?"})
	p := r.prompt("g1")
	if p.Kind != etui.Approval || p.Text != "May I?" {
		t.Fatalf("%+v", p)
	}
	f.d.LoseReplies(1)
	ctx := t.Context()
	if err := r.src.Answer(ctx, etui.Answer{PromptID: "g1", Decision: etui.Reject, Reason: "not yet"}); err != nil {
		t.Fatal(err)
	}
	if k := f.d.AnswerKeys(); len(k) != 2 || k[0] != k[1] {
		t.Fatal(k)
	}
	if a := f.d.Answers(); len(a) != 1 || a[0].Decision != "reject" || a[0].Reason != "not yet" {
		t.Fatalf("%+v", a)
	}
	r.until(func(e etui.Event) bool { return e.Settled != nil && e.Settled.PromptID == "g1" })

	// Settled elsewhere, and a run that ended.
	f.d.Open(id, fakedaemon.Gate{ID: "g2", Kind: "question", Prompt: "Which?", Choices: []string{"a", "b"}})
	r.prompt("g2")
	f.d.Settle("g2", "a")
	if err := r.src.Answer(ctx, etui.Answer{PromptID: "g2", Text: "b"}); !errors.Is(err, etui.ErrSettled) {
		t.Fatal(err)
	}
	f.d.Open(id, fakedaemon.Gate{ID: "g3", Kind: "approval", Prompt: "Go?"})
	r.prompt("g3")
	f.d.Step(id, "say last")
	f.d.End(id, "completed", `{"summary":"all done"}`)
	if err := r.src.Answer(ctx, etui.Answer{PromptID: "g3", Decision: etui.Approve}); !errors.Is(err, etui.ErrSettled) {
		t.Fatal(err)
	}
	end := r.until(func(e etui.Event) bool { return e.State.Final() })
	if end.State != etui.Finished || end.Result != "all done" {
		t.Fatalf("%+v", end)
	}
	last := r.seen[len(r.seen)-3:]
	if last[0].Step != "last" || last[1].Settled == nil {
		t.Fatalf("%+v", last)
	}
}

// A question that was not answered because the settings cannot be read says
// that, not that the program is too old.
func TestSettingsThatCannotBeReadAreNotAnOldProgram(t *testing.T) {
	f := newFixture(t)
	f.program("centurion", "echo 'error: /h/config.toml:1: a table header is not closed' >&2; exit 1")
	err := f.c.Check(t.Context(), []Need{{Tool: "centurion", Args: []string{"eval", "/dev/null/no"}, Says: "is not a directory"}})
	if err == nil || strings.Contains(err.Error(), "too old") || !strings.Contains(err.Error(), "config.toml:1: a table header is not closed") {
		t.Fatal(err)
	}
}
