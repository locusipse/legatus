// Package fakehost stands in for `claude` in tests of the workflows: it
// answers their model turns from replies written by hand. Its replies say
// nothing about what a model would propose.
package fakehost

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/standin"
)

// Env names the file of replies for a test binary that runs as the host.
const Env = "LGS_FAKE_HOST"

// Replies are the answers, by task. A list holds the first answer and those
// given after each proposal that was not taken.
type Replies struct {
	// Repair is by the old name of the item.
	Repair map[string][]Repair `json:"repair"`
	// CatchUp is the drafts.
	CatchUp []CatchUp `json:"catch_up"`
	// Onboard is the groupings, by the first repository of the facts.
	Onboard map[string][]Onboard `json:"onboard"`
	// Assess is the profiles drafted, by repository: the draft after each that
	// was not taken. One with none gives no command.
	Assess map[string][]Assess `json:"assess"`
	// Build is what the builder of a unit writes, by unit: content by path. A
	// unit with none writes a file of its name. The judge passes every eval,
	// and fails each when a file it was given holds BROKEN.
	Build map[string]map[string]string `json:"build"`
	// Reads is what the builder of a unit asks to open before it writes.
	Reads map[string][]string `json:"reads"`
	// BuildUSD is what each turn of a build and each draft of a profile costs,
	// when it is set.
	BuildUSD float64 `json:"build_usd"`
	// BuildMS is how long each turn of a build takes, when it is set.
	BuildMS int `json:"build_ms"`
	// Review is what the reviewer answers, a turn each: the answer of a turn is
	// the one after the files it was given. With none it finds nothing.
	Review []Review `json:"review"`
	// Reviews is what the reviewer answers review by review, when it is set:
	// those of the last count for all after it. It goes before Review.
	Reviews [][]Review `json:"reviews"`
	// Patch is what the builder of a patch writes, by unit: content by path. A
	// unit with none writes the files of Build.
	Patch map[string]map[string]string `json:"patch"`
	// Wrong makes the builder of a patch say that a unit's finding is wrong.
	Wrong map[string]string `json:"wrong"`
	// Gives is what the judge answers when asked whether a patch changed what a
	// unit gives, by unit: "yes", "no" or "unsure", else "no".
	Gives map[string]string `json:"gives"`
	// Second is what a second look answers, by the title of the finding: a turn
	// each, as Review. With none it says that the design has a gap.
	Second map[string][]Second `json:"second"`
	// Answers is the drafts of the change that follows from answered questions,
	// with none one that edits nothing.
	Answers []CatchUp `json:"answers"`
	// NoVerdicts makes the judge answer with none.
	NoVerdicts bool `json:"no_verdicts"`
}

// Review is one answer of the reviewer: the files it asks for, or what it
// found. Fails is as for a Repair.
type Review struct {
	Read     []map[string]string `json:"read"`
	Findings []map[string]any    `json:"findings"`
	Gone     []string            `json:"gone"` // the open findings it says are gone
	Fails    string              `json:"fails,omitempty"`
	USD      float64             `json:"usd,omitempty"`
}

// Second is one answer of a second look. An edit names its node by the name of
// its unit. Fails is as for a Repair.
type Second struct {
	Read      []map[string]string `json:"read"`
	Is        string              `json:"is"`
	Unit      string              `json:"unit"`
	Quote     string              `json:"quote"`
	Plan      string              `json:"plan"`
	Question  string              `json:"question"`
	Options   []string            `json:"options"`
	Recommend int                 `json:"recommend"`
	Undo      string              `json:"undo"`
	Edits     []Edit              `json:"edits"`
	Why       string              `json:"why"`
	Fails     string              `json:"fails,omitempty"`
}

// Repair is what replaces an item.
type Repair struct {
	Items []string `json:"items"`
	Why   string   `json:"why"`
	// Fails makes the turn go wrong: FailsShape answers in a shape that was
	// not asked for, at USD dollars; FailsDies ends with no result.
	Fails string  `json:"fails,omitempty"`
	USD   float64 `json:"usd,omitempty"`
}

// The ways a turn fails.
const (
	FailsShape = "shape"
	FailsDies  = "dies"
)

// CatchUp is a draft. An edit names its node by name; the edit of a node the
// turn does not have is left out.
type CatchUp struct {
	Edits []Edit `json:"edits"`
	Why   string `json:"why"`
}

// Edit is one edit of a draft.
type Edit struct {
	Node     string         `json:"node"`
	Manifest map[string]any `json:"manifest,omitempty"`
	Text     string         `json:"text,omitempty"`
}

// Onboard is one grouping of repositories into projects, as the model's
// object. Fails and USD are as for a Repair.
type Onboard struct {
	Reply json.RawMessage `json:"reply,omitempty"`
	Fails string          `json:"fails,omitempty"`
	USD   float64         `json:"usd,omitempty"`
}

// Assess is one draft of a profile, as the model's object.
type Assess struct {
	Commands []map[string]any `json:"commands"`
	Why      string           `json:"why"`
}

// Budgets are the cost limits of the turns the script in dir was called for,
// as given.
func Budgets(dir string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "replies.json.budgets"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	return strings.Fields(string(data)), err
}

// Script writes replies and a program that answers with them into dir, and
// returns the program.
func Script(t testing.TB, dir string, r Replies) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	replies, program := filepath.Join(dir, "replies.json"), filepath.Join(dir, "claude")
	if err := os.WriteFile(replies, data, 0o600); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\n%s='%s' exec '%s' \"$@\"\n", Env, replies, self)
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return program
}

// Main answers one call of the host; a test binary calls it when Env is set.
func Main() int {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(standin.Version)
		return 0
	}
	file := os.Getenv(Env)
	if i := slices.Index(os.Args, "--max-budget-usd"); i >= 0 && i+1 < len(os.Args) {
		if f, err := os.OpenFile(file+".budgets", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(f, os.Args[i+1])
			f.Close()
		}
	}
	if err := answer(file, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "the stand-in:", err)
		return 1
	}
	return 0
}

type task struct {
	Task     string `json:"task"`
	Old      struct{ Names []string }
	Nodes    []struct{ ID, Name string }
	Feedback []json.RawMessage `json:"feedback"`
	Unit     string            `json:"unit"`
	Opened   []struct {
		Path, Content string
	} `json:"opened"`
	Evals    []struct{ ID string }
	Findings []json.RawMessage `json:"findings"`
	Finding  struct{ Title string }
	Units    []struct{ Unit, Node string }
	Last     bool
	Facts    struct {
		Repositories []struct{ Repository string }
		Repository   string // of an assessment
	}
}

// edits words the edits as a model gives them.
func (x task) edits(list []Edit) ([]map[string]string, error) {
	edits := []map[string]string{}
	for _, e := range list {
		id := slices.IndexFunc(x.Nodes, func(n struct{ ID, Name string }) bool { return n.Name == e.Node })
		if id < 0 {
			continue
		}
		manifest := ""
		if e.Manifest != nil {
			m, err := json.Marshal(e.Manifest)
			if err != nil {
				return nil, err
			}
			manifest = string(m)
		}
		edits = append(edits, map[string]string{"node": x.Nodes[id].ID, "manifest": manifest, "text": e.Text})
	}
	return edits, nil
}

func pick[T any](list []T, at int) (T, bool) {
	var none T
	if len(list) == 0 {
		return none, false
	}
	return list[min(at, len(list)-1)], true
}

func answer(file string, in io.Reader, out io.Writer) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var r Replies
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	prompt, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	var x task
	if !standin.Task(string(prompt), &x) {
		return fmt.Errorf("the prompt has no task")
	}
	var said any
	if x.Unit != "" || x.Task == "review" {
		time.Sleep(time.Duration(r.BuildMS) * time.Millisecond)
	}
	cost := 0.001
	switch x.Task {
	case "repair":
		reply, ok := pick(r.Repair[strings.Join(x.Old.Names, ", ")], len(x.Feedback))
		if !ok {
			return fmt.Errorf("no reply for %v", x.Old.Names)
		}
		if reply.Items == nil {
			reply.Items = []string{}
		}
		said = map[string]any{"items": reply.Items, "why": reply.Why}
		switch reply.Fails {
		case FailsDies:
			return fmt.Errorf("it died")
		case FailsShape:
			said, cost = map[string]any{"items": "price"}, reply.USD
		}
	case "onboard":
		if len(x.Facts.Repositories) == 0 {
			return fmt.Errorf("no repository to group")
		}
		reply, ok := pick(r.Onboard[x.Facts.Repositories[0].Repository], len(x.Feedback))
		if !ok {
			return fmt.Errorf("no grouping for %s", x.Facts.Repositories[0].Repository)
		}
		said = reply.Reply
		switch reply.Fails {
		case FailsDies:
			return fmt.Errorf("it died")
		case FailsShape:
			said, cost = map[string]any{"projects": "none"}, reply.USD
		}
	case "assess":
		reply, _ := pick(r.Assess[x.Facts.Repository], len(x.Feedback))
		if reply.Commands == nil {
			reply.Commands = []map[string]any{}
		}
		said = map[string]any{"commands": reply.Commands, "why": reply.Why}
	case "catch-up":
		reply, ok := pick(r.CatchUp, len(x.Feedback))
		if !ok {
			return fmt.Errorf("no draft")
		}
		edits, err := x.edits(reply.Edits)
		if err != nil {
			return err
		}
		said = map[string]any{"edits": edits, "why": reply.Why}
	case "answers":
		reply, _ := pick(r.Answers, len(x.Feedback))
		edits, err := x.edits(reply.Edits)
		if err != nil {
			return err
		}
		said = map[string]any{"edits": edits, "why": reply.Why}
	case "check", "question":
		reply, ok := pick(r.Second[x.Finding.Title], 0)
		if x.Last && ok {
			reply = r.Second[x.Finding.Title][len(r.Second[x.Finding.Title])-1]
		}
		if !ok {
			reply = Second{Is: "gap", Question: "What is meant?", Options: []string{"Say it in the design."}, Recommend: 1, Undo: "cheap"}
		}
		for _, u := range x.Units {
			x.Nodes = append(x.Nodes, struct{ ID, Name string }{u.Node, u.Unit})
		}
		edits, err := x.edits(reply.Edits)
		if err != nil {
			return err
		}
		if reply.Read == nil {
			reply.Read = []map[string]string{}
		}
		if reply.Options == nil {
			reply.Options = []string{}
		}
		said = map[string]any{"read": reply.Read, "is": reply.Is, "unit": reply.Unit, "quote": reply.Quote, "plan": reply.Plan,
			"question": reply.Question, "options": reply.Options, "recommend": reply.Recommend, "undo": reply.Undo, "edits": edits, "why": reply.Why}
		switch reply.Fails {
		case FailsDies:
			return fmt.Errorf("it died")
		case FailsShape:
			said = map[string]any{"is": "code"}
		}
	case "gives":
		changed := r.Gives[x.Unit]
		if changed == "" {
			changed = "no"
		}
		said = map[string]any{"changed": changed, "why": "the stand-in says so"}
	case "patch":
		files := r.Patch[x.Unit]
		if files == nil {
			files = r.Build[x.Unit]
		}
		// "{n}" in a content is the number of the patch's turn.
		turns := 1
		if data, err := os.ReadFile(file + ".patches"); err == nil {
			turns += len(data)
		}
		if err := os.WriteFile(file+".patches", []byte(strings.Repeat("x", turns)), 0o600); err != nil {
			return err
		}
		write := []map[string]string{}
		if r.Wrong[x.Unit] == "" {
			for path, content := range files {
				content = strings.ReplaceAll(content, "{n}", strconv.Itoa(turns))
				write = append(write, map[string]string{"path": path, "content": content})
			}
		}
		said = map[string]any{"read": []string{}, "write": write, "delete": []string{}, "wrong": r.Wrong[x.Unit]}
	case "build":
		files := r.Build[x.Unit]
		if files == nil {
			files = map[string]string{x.Unit + ".txt": x.Unit + "\n"}
		}
		write := []map[string]string{}
		for path, content := range files {
			write = append(write, map[string]string{"path": path, "content": content})
		}
		read := []string{}
		for _, path := range r.Reads[x.Unit] {
			if !slices.ContainsFunc(x.Opened, func(f struct{ Path, Content string }) bool { return f.Path == path }) {
				read, write = r.Reads[x.Unit], []map[string]string{}
			}
		}
		said = map[string]any{"read": read, "write": write, "delete": []string{}}
	case "review":
		reply := Review{}
		if len(r.Reviews) > 0 {
			// The first turn of a review is the one that has opened nothing.
			n := 0
			if data, err := os.ReadFile(file + ".reviews"); err == nil {
				n = len(data)
			}
			if len(x.Opened) == 0 {
				n++
				if err := os.WriteFile(file+".reviews", []byte(strings.Repeat("x", n)), 0o600); err != nil {
					return err
				}
			}
			r.Review = r.Reviews[min(max(n, 1), len(r.Reviews))-1]
		}
		// A turn that is given what it asked for has had the answers before.
		at := 0
		for at < len(r.Review)-1 && len(r.Review[at].Read) > 0 && len(x.Opened) >= len(r.Review[at].Read) {
			at++
		}
		if len(r.Review) > 0 {
			reply = r.Review[at]
		}
		if reply.Read == nil {
			reply.Read = []map[string]string{}
		}
		if reply.Findings == nil {
			reply.Findings = []map[string]any{}
		}
		for _, f := range reply.Findings {
			for _, name := range []string{"plan", "repeats"} {
				if _, ok := f[name]; !ok {
					f[name] = ""
				}
			}
		}
		if reply.Gone == nil {
			reply.Gone = []string{}
		}
		said = map[string]any{"read": reply.Read, "findings": reply.Findings, "gone": reply.Gone}
		switch reply.Fails {
		case FailsDies:
			return fmt.Errorf("it died")
		case FailsShape:
			said, cost = map[string]any{"read": "everything"}, reply.USD
		}
	case "judge":
		verdicts := []map[string]any{}
		status, detail := "pass", "it holds"
		seen := []string{}
		for _, f := range x.Opened {
			seen = append(seen, f.Path+": read")
			if strings.Contains(f.Content, "BROKEN") {
				status, detail = "fail", "a file says BROKEN"
			}
		}
		if len(seen) == 0 {
			seen = []string{"a file"}
		}
		for _, e := range x.Evals {
			if r.NoVerdicts {
				break
			}
			verdicts = append(verdicts, map[string]any{"id": e.ID, "status": status, "detail": detail, "evidence": seen})
		}
		said = map[string]any{"read": []string{}, "verdicts": verdicts}
	default:
		return fmt.Errorf("unknown task %q", x.Task)
	}
	if r.BuildUSD > 0 && slices.Contains([]string{"assess", "build", "judge", "review", "patch", "gives", "check", "question"}, x.Task) {
		cost = r.BuildUSD
	}
	return standin.Result(out, said, cost)
}
