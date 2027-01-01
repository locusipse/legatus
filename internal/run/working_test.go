package run

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	etui "github.com/locusipse/etui-go"

	"github.com/locusipse/legatus/internal/fakedaemon"
)

// naming names what follows the colon of a step key.
var naming = View{Working: func(key string) string {
	_, name, _ := strings.Cut(key, ":")
	return name
}}

func lines(seen []etui.Event) (out []string) {
	for _, e := range seen {
		if e.Progress != "" {
			out = append(out, e.Progress)
		}
	}
	return out
}

// follower is a run joined by a program that did not start it.
func follower(t *testing.T, view View) (*fixture, string, func() *reader) {
	f := newFixture(t)
	id := f.begin(work)
	return f, id, func() *reader {
		d, err := f.c.daemon()
		if err != nil {
			t.Fatal(err)
		}
		return &reader{t: t, src: newSource(d, id, view)}
	}
}

func progress(r *reader, line string) {
	r.t.Helper()
	r.until(func(e etui.Event) bool { return e.Progress == "a model is working: "+line })
}

func TestALineNamesWhatEachModelWorksOn(t *testing.T) {
	f, id, join := follower(t, naming)
	// Runs of runs, as units in groups are, at work before anyone follows.
	f.d.Add("group", id)
	f.d.Add("one", "group")
	f.d.Add("two", "group")
	f.d.Step("one", "turn-1:plain.clip")
	f.d.Turn("one", "claude", "sonnet")
	f.d.Step("two", "turn-1:plain.pad")
	f.d.Turn("two", "claude", "sonnet")
	r := join()
	progress(r, "plain.clip (claude sonnet), plain.pad (claude sonnet)")
	// A run that builds several units goes on with the next.
	f.d.Step("one", "turn-2:plain.trim")
	f.d.Turn("one", "claude", "sonnet")
	progress(r, "plain.trim (claude sonnet), plain.pad (claude sonnet)")
	f.d.TurnDone("one")
	progress(r, "plain.pad (claude sonnet)")
	want := []string{
		"a model is working: plain.clip (claude sonnet), plain.pad (claude sonnet)",
		"a model is working: plain.trim (claude sonnet), plain.pad (claude sonnet)",
		"a model is working: plain.pad (claude sonnet)",
	}
	if got := lines(r.seen); !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	// Each turn was asked about once, however often the run was read.
	f.d.Step(id, "more")
	f.d.End(id, "completed", `"Built."`)
	r.until(func(e etui.Event) bool { return e.State == etui.Finished })
	if f.d.Gets("one") != 2 || f.d.Gets("two") != 1 {
		t.Fatal(f.d.Gets("one"), f.d.Gets("two"))
	}
}

func TestAModelThatCannotBeToldIsNamedAsBefore(t *testing.T) {
	f, id, join := follower(t, naming)
	f.d.Add("known", id)
	f.d.Add("unknown", id)
	f.d.Step("known", "turn-1:plain.clip")
	f.d.Turn("known", "claude", "sonnet")
	// As a run of an earlier workflow keys its turns, and one with no step.
	f.d.Step("unknown", "turn-1")
	f.d.Turn("unknown", "claude", "sonnet")
	f.d.Turn(id, "codex", "gpt")
	r := join()
	progress(r, "codex gpt, plain.clip (claude sonnet), claude sonnet")
	f.d.End(id, "completed", `"Built."`)
	if e := r.until(func(e etui.Event) bool { return e.State != 0 && e.State != etui.Working }); e.State != etui.Finished || e.Result != "Built." {
		t.Fatalf("%+v", e)
	}
}

func TestAViewThatNamesNothingAsksNothingMore(t *testing.T) {
	f, id, join := follower(t, View{})
	f.d.Add("child", id)
	f.d.Step("child", "turn-1:plain.clip")
	f.d.Turn("child", "claude", "sonnet")
	r := join()
	progress(r, "claude sonnet")
	f.d.End(id, "completed", `"Repaired."`)
	r.until(func(e etui.Event) bool { return e.State == etui.Finished })
	if f.d.Gets("child") != 0 {
		t.Fatal(f.d.Gets("child"))
	}
}

func TestALineSaysWhatAStepWaitsFor(t *testing.T) {
	f, id, join := follower(t, naming)
	f.d.Add("unit", id)
	held := func(run string) map[string]any { return map[string]any{"run_id": run, "waits_for_slot": false} }
	wait := func(run string, forOne bool) map[string]any {
		return map[string]any{"run_id": run, "waits_for_slot": forOne}
	}
	heavy := func(holders, waiters []any) map[string]any {
		return map[string]any{"name": "heavy", "capacity": 1, "holders": holders, "waiters": waiters}
	}
	// Another run holds the slot a step of this one waits for.
	f.d.Pools(heavy([]any{held("other")}, []any{wait("unit", true), wait("stranger", true)}))
	r := join()
	said := func(line string) { r.until(func(e etui.Event) bool { return e.Progress == line }) }
	said("waiting for a slot of the pool heavy, held by a step of run other")
	f.d.Pools(heavy([]any{map[string]any{"label": "make test"}}, []any{wait("unit", true)}))
	said("waiting for a slot of the pool heavy, held by the command \"make test\"")
	// What waits for something else waits for no slot.
	f.d.Pools(heavy([]any{held("other")}, []any{wait("unit", false), wait("stranger", true)}))
	said("no step waits for a slot any more")
}

func TestADaemonWithNoPoolsIsNotAskedForThem(t *testing.T) {
	f := newFixture(t)
	f.d.Without("pool.list")
	id := f.begin(work)
	d, err := f.c.daemon()
	if err != nil {
		t.Fatal(err)
	}
	r := &reader{t: t, src: newSource(d, id, naming)}
	r.until(func(e etui.Event) bool { return e.State == etui.Working })
	if got := f.d.Calls("pool.list"); got != 0 {
		t.Error("asked", got, "times")
	}
}

// The commands that run are said, and for how long; and no model is said to
// work once none does.
func TestALineSaysWhatCommandsRun(t *testing.T) {
	view := naming
	view.Command = func(key string) string {
		what, ok := strings.CutPrefix(key, "run:")
		if !ok {
			return ""
		}
		return what
	}
	f, id, join := follower(t, view)
	f.d.Add("unit", id)
	f.d.Step("unit", "turn-1:shelf")
	f.d.Turn("unit", "claude", "sonnet")
	r := join()
	progress(r, "shelf (claude sonnet)")
	f.d.TurnDone("unit")
	line := func(want string) {
		t.Helper()
		r.until(func(e etui.Event) bool { return e.Progress == want })
	}
	line("no model or command is running")
	f.d.Activity("unit", "activity.scheduled", "run:make test", "a1", time.Now().Add(-95*time.Second))
	line("running: make test (1m30s)")
	f.d.Activity("unit", "activity.scheduled", "run:make lint", "a2", time.Now())
	line("running: make test (1m30s), make lint")
	f.d.Activity("unit", "activity.completed", "run:make test", "a1", time.Now())
	line("running: make lint")
	f.d.Step("unit", "turn-2:shelf")
	f.d.Turn("unit", "claude", "sonnet")
	line("a model is working: shelf (claude sonnet); running: make lint")
	f.d.Activity("unit", "activity.failed", "run:make lint", "a2", time.Now())
	f.d.TurnDone("unit")
	line("no model or command is running")
	f.d.End(id, "completed", `"Built."`)
	r.until(func(e etui.Event) bool { return e.State == etui.Finished })
}

// A command whose step waits for a slot has not started: it is not said to run,
// and its time starts when it has its slot.
func TestACommandThatWaitsForASlotIsNotRunning(t *testing.T) {
	view := naming
	view.Command = func(key string) string {
		what, _ := strings.CutPrefix(key, "run:")
		return what
	}
	f, id, join := follower(t, view)
	f.d.Add("unit", id)
	f.d.Pools(map[string]any{"name": "heavy", "holders": []any{map[string]any{"run_id": "other"}},
		"waiters": []any{map[string]any{"run_id": "unit", "waits_for_slot": true}}})
	f.d.Activity("unit", "activity.scheduled", "run:make test", "a1", time.Now().Add(-95*time.Second))
	r := join()
	r.until(func(e etui.Event) bool {
		if strings.HasPrefix(e.Progress, "running:") {
			t.Fatal(e.Progress)
		}
		return strings.HasPrefix(e.Progress, "waiting for a slot")
	})
	f.d.Pools()
	f.d.Step("unit", "turn-1:shelf")
	r.until(func(e etui.Event) bool { return e.Progress == "running: make test" })
}

// A daemon that says it is stopping while the run has not ended was stopped by
// a person, also between two turns: the screen starts none and says so, and
// goes on once one runs. One that breaks off is started again.
func TestAStoppedDaemonIsNotStartedWhileAtWork(t *testing.T) {
	for name, c := range map[string]struct {
		turn, shutdown, starts bool
	}{
		"stopped at work":       {true, true, false},
		"stopped between turns": {false, true, false},
		"broke off at work":     {true, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			view := naming
			view.Stop = "lgs build --stop"
			f, id, join := follower(t, view)
			f.program("centuriond", "echo x >>'"+f.root+"/starts'; exit 1")
			starts := func() int {
				data, _ := os.ReadFile(filepath.Join(f.root, "starts"))
				return len(data)
			}
			if c.turn {
				f.d.Turn(id, "claude", "sonnet")
			}
			r := join()
			if c.turn {
				progress(r, "claude sonnet")
			} else {
				r.until(func(e etui.Event) bool { return e.State == etui.Working })
			}
			if c.shutdown {
				f.d.Stopping()
			}
			f.d.Down()
			src := r.src
			var err error
			for err == nil {
				_, err = r.st.Next(t.Context())
			}
			r.st.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			_, err = src.Follow(ctx, 0)
			if c.starts {
				if starts() == 0 {
					t.Fatal("no daemon was started")
				}
				return
			}
			if err == nil || starts() != 0 || !strings.Contains(err.Error(), "Centurion was stopped") || !strings.Contains(err.Error(), "lgs build --stop") {
				t.Fatal(starts(), err)
			}
			// Someone starts it again.
			if err := f.d.Up(); err != nil {
				t.Fatal(err)
			}
			st, err := src.Follow(t.Context(), 0)
			if err != nil {
				t.Fatal(err)
			}
			st.Close()
		})
	}
}

// At a question the one line about the stop that the screen has room for says
// that an answer takes the work up, and it does.
func TestAStopAtAQuestionSaysThatAnAnswerStartsIt(t *testing.T) {
	f, id, join := follower(t, naming)
	f.d.Open(id, fakedaemon.Gate{ID: "g1", Kind: "question", Prompt: "Which?"})
	r := join()
	r.prompt("g1")
	f.d.Stopping()
	r.until(func(e etui.Event) bool { return e.Progress == "Centurion was stopped; an answer starts it again" })
	// The screen says the same where it words why it is not connected.
	f.d.Down()
	if _, err := r.src.Follow(t.Context(), 0); err == nil || err.Error() != "the daemon of Centurion was stopped; an answer starts it again" {
		t.Fatal(err)
	}
}
