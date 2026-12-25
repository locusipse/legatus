package run

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	etui "github.com/locusipse/etui-go"
)

// The programs of a built Centurion, without which the test is skipped.
const (
	envCenturion  = "LGTS_E2E_CENTURION"
	envCenturiond = "LGTS_E2E_CENTURIOND"
)

// Against the real programs: start, join, answer a question and an approval,
// lose the daemon, follow to the end, and stop a second run. Every home is
// temporary, and the only daemon stopped is the one of that home.
func TestWithARealCenturion(t *testing.T) {
	centurion, centuriond := os.Getenv(envCenturion), os.Getenv(envCenturiond)
	if centurion == "" || centuriond == "" {
		t.Skipf("set %s and %s to a built Centurion", envCenturion, envCenturiond)
	}
	root, err := os.MkdirTemp("/tmp", "lge")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	bin, home := filepath.Join(root, "bin"), filepath.Join(root, "c")
	for _, d := range []string{bin, home} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, program := range map[string]string{"centurion": centurion, "centuriond": centuriond} {
		if err := os.Symlink(program, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	folder, err := filepath.Abs("testdata/workflows")
	if err != nil {
		t.Fatal(err)
	}
	config := "[workflow_folder.\"example\"]\npath = \"" + folder + "\"\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("CENTURION_HOME", home)
	t.Setenv("CENTURION_DATABASE", "")
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	var said []string
	c := &Client{Home: filepath.Join(root, "l"), Self: os.Args[0], Version: "test",
		Say: func(f string, a ...any) { said = append(said, strings.TrimSpace(f)) }}
	d, err := c.daemon()
	if err != nil {
		t.Fatal(err)
	}
	// Only this home's daemon, by its own command.
	defer func() {
		if _, err := c.command(context.Background(), "centurion", "serve", "stop"); err != nil {
			t.Error(err)
		}
	}()

	req := Request{Workflow: "example/paint", Work: "shed", Input: map[string]string{"wall": "shed"}}
	begin := func() string {
		t.Helper()
		names, err := c.listed(ctx, "centurion", req.Workflow)
		if err != nil {
			t.Fatal(err)
		}
		dc, err := d.connect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer dc.Close()
		id, err := c.begin(ctx, d, dc, "centurion", names, req)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := begin()
	if again := begin(); again != id || len(said) != 1 {
		t.Fatalf("a second start: %s and %s, %v", id, again, said)
	}

	src := newSource(d, id, View{})
	var seen []etui.Event
	var seq uint64
	// until reads events, on a new stream when one breaks, until ok.
	until := func(ok func(etui.Event) bool) etui.Event {
		t.Helper()
		for ctx.Err() == nil {
			st, err := src.Follow(ctx, seq)
			if err != nil {
				t.Log(err)
				continue
			}
			for {
				e, err := st.Next(ctx)
				if err != nil {
					t.Log(err)
					break
				}
				if e.Seq != seq+1 {
					t.Fatalf("event %d after %d", e.Seq, seq)
				}
				seq = e.Seq
				seen = append(seen, e)
				if ok(e) {
					st.Close()
					return e
				}
			}
			st.Close()
		}
		t.Fatalf("no such event in %+v", seen)
		return etui.Event{}
	}
	prompt := func(kind etui.PromptKind) *etui.Prompt {
		return until(func(e etui.Event) bool { return e.Prompt != nil && e.Prompt.Kind == kind }).Prompt
	}
	q := prompt(etui.Question)
	if q.Text != "Which colour for the shed?" || strings.Join(q.Choices, ",") != "red,blue" {
		t.Fatalf("%+v", q)
	}
	if err := src.Answer(ctx, etui.Answer{PromptID: q.ID, Text: "blue"}); err != nil {
		t.Fatal(err)
	}
	// The same answer again is the same request; another is settled already.
	if err := src.Answer(ctx, etui.Answer{PromptID: q.ID, Text: "blue"}); err != nil {
		t.Fatal(err)
	}
	if err := src.Answer(ctx, etui.Answer{PromptID: q.ID, Text: "red"}); err == nil || !strings.Contains(err.Error(), "settled") {
		t.Fatal(err)
	}
	a := prompt(etui.Approval)
	if a.Text != "Paint the shed blue." {
		t.Fatalf("%q", a.Text)
	}
	// The daemon goes away with the run at its gate, and is started again.
	if _, err := c.command(ctx, "centurion", "serve", "stop"); err != nil {
		t.Fatal(err)
	}
	if err := src.Answer(ctx, etui.Answer{PromptID: a.ID, Decision: etui.Approve}); err != nil {
		t.Fatal(err)
	}
	end := until(func(e etui.Event) bool { return e.State.Final() })
	if end.State != etui.Finished || end.Result != "The shed is blue." {
		t.Fatalf("%+v", end)
	}

	// The finished work is not joined: a new run does it, and is followed with
	// no terminal, then stopped.
	next := begin()
	if next == id {
		t.Fatal("joined an ended run")
	}
	var out bytes.Buffer
	c.Out, c.In = &out, strings.NewReader("")
	short, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if err := c.Follow(short, next); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"run " + next, "Which colour for the shed?", "lgts centurion gate answer"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	if err := c.Cancel(ctx, next); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err = c.Follow(ctx, next)
	wantCode(t, err, ExitFailed)
	if !strings.Contains(out.String(), "state: cancelled") {
		t.Error(out.String())
	}
	wantCode(t, c.Follow(ctx, "nothing"), ExitFailed)

	// The commands printed outside a terminal answer the run.
	id = begin()
	src, seen, seq = newSource(d, id, View{}), nil, 0
	q = prompt(etui.Question)
	if _, err := c.command(ctx, "centurion", "gate", "answer", q.ID, "red"); err != nil {
		t.Fatal(err)
	}
	a = prompt(etui.Approval)
	if _, err := c.command(ctx, "centurion", "gate", "reject", a.ID, "--reason", "why"); err != nil {
		t.Fatal(err)
	}
	end = until(func(e etui.Event) bool { return e.State.Final() })
	if end.State != etui.Failed || end.Error != "The shed was not painted." {
		t.Fatalf("%+v", end)
	}
}
