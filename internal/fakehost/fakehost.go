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
	"strings"
	"testing"
)

// Env names the file of replies for a test binary that runs as the host.
const Env = "LGTS_FAKE_HOST"

// Replies are the answers, by task. A list holds the first answer and those
// given after each proposal that was not taken.
type Replies struct {
	// Repair is by the old name of the item.
	Repair map[string][]Repair `json:"repair"`
	// CatchUp is the drafts.
	CatchUp []CatchUp `json:"catch_up"`
	// Onboard is the groupings, by the first repository of the facts.
	Onboard map[string][]Onboard `json:"onboard"`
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
		fmt.Println("2.1.339 (Claude Code)")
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
	Facts    struct {
		Repositories []struct{ Repository string }
	}
}

// taskOf is the last JSON object of the prompt that names a task.
func taskOf(prompt string) (task, bool) {
	var found task
	ok := false
	for at := 0; ; {
		i := strings.Index(prompt[at:], `{"`)
		if i < 0 {
			return found, ok
		}
		at += i
		d := json.NewDecoder(strings.NewReader(prompt[at:]))
		var x task
		if d.Decode(&x) == nil && x.Task != "" {
			found, ok = x, true
			at += int(d.InputOffset())
		} else {
			at++
		}
	}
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
	x, ok := taskOf(string(prompt))
	if !ok {
		return fmt.Errorf("the prompt has no task")
	}
	var said any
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
	case "catch-up":
		reply, ok := pick(r.CatchUp, len(x.Feedback))
		if !ok {
			return fmt.Errorf("no draft")
		}
		edits := []map[string]string{}
		for _, e := range reply.Edits {
			id := slices.IndexFunc(x.Nodes, func(n struct{ ID, Name string }) bool { return n.Name == e.Node })
			if id < 0 {
				continue
			}
			manifest := ""
			if e.Manifest != nil {
				m, err := json.Marshal(e.Manifest)
				if err != nil {
					return err
				}
				manifest = string(m)
			}
			edits = append(edits, map[string]string{"node": x.Nodes[id].ID, "manifest": manifest, "text": e.Text})
		}
		said = map[string]any{"edits": edits, "why": reply.Why}
	default:
		return fmt.Errorf("unknown task %q", x.Task)
	}
	const session = "00000000-0000-4000-8000-000000000001"
	enc := json.NewEncoder(out)
	if err := enc.Encode(map[string]any{"type": "system", "subtype": "init", "session_id": session, "tools": []any{}, "model": "stand-in"}); err != nil {
		return err
	}
	return enc.Encode(map[string]any{
		"type": "result", "subtype": "success", "is_error": false, "stop_reason": "end_turn", "session_id": session,
		"num_turns": 1, "duration_ms": 1, "total_cost_usd": cost,
		"usage":      map[string]any{"input_tokens": 1, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0, "output_tokens": 1},
		"modelUsage": map[string]any{"stand-in": map[string]any{"inputTokens": 1}}, "permission_denials": []any{}, "result": "",
		"structured_output": map[string]any{"answer": said, "tool_calls": nil},
	})
}
