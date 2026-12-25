// Package standin stands in for the programs a run calls, where nothing must
// be called: `claude`, for the dry run of a handoff and for the tests of the
// workflows, and the forma program's build steps, for the dry run. It reads no
// repository, writes nothing and calls no model.
package standin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Version is what the stand-in host answers to --version.
const Version = "2.1.339 (Claude Code)"

const session = "00000000-0000-4000-8000-000000000001"

// Task decodes into x the last JSON object of the prompt that names a task,
// and reports whether there is one.
func Task(prompt string, x any) bool {
	var found []byte
	for at := 0; ; {
		i := strings.Index(prompt[at:], `{"`)
		if i < 0 {
			return found != nil && json.Unmarshal(found, x) == nil
		}
		at += i
		d := json.NewDecoder(strings.NewReader(prompt[at:]))
		var named struct {
			Task string `json:"task"`
		}
		var raw json.RawMessage
		if d.Decode(&raw) == nil && json.Unmarshal(raw, &named) == nil && named.Task != "" {
			found = raw
			at += int(d.InputOffset())
		} else {
			at++
		}
	}
}

// Result writes what a host writes for a turn that answered said at usd
// dollars.
func Result(out io.Writer, said any, usd float64) error {
	enc := json.NewEncoder(out)
	if err := enc.Encode(map[string]any{"type": "system", "subtype": "init", "session_id": session, "tools": []any{}, "model": "stand-in"}); err != nil {
		return err
	}
	return enc.Encode(map[string]any{
		"type": "result", "subtype": "success", "is_error": false, "stop_reason": "end_turn", "session_id": session,
		"num_turns": 1, "duration_ms": 1, "total_cost_usd": usd,
		"usage":      map[string]any{"input_tokens": 1, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0, "output_tokens": 1},
		"modelUsage": map[string]any{"stand-in": map[string]any{"inputTokens": 1}}, "permission_denials": []any{}, "result": "",
		"structured_output": map[string]any{"answer": said, "tool_calls": nil},
	})
}

// Builder answers one call of the host for a turn of a build: the builder
// writes nothing and asks for nothing, and the judge gives no verdict.
func Builder(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 1 && args[0] == "--version" {
		_, err := fmt.Fprintln(out, Version)
		return err
	}
	prompt, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	var x struct {
		Task string `json:"task"`
	}
	if !Task(string(prompt), &x) {
		return errors.New("the prompt has no task")
	}
	none := []any{}
	switch x.Task {
	case "build":
		return Result(out, map[string]any{"read": none, "write": none, "delete": none}, 0)
	case "judge":
		return Result(out, map[string]any{"read": none, "verdicts": none}, 0)
	}
	return fmt.Errorf("a build has no task %q", x.Task)
}

// Answers is what the stand-in forma answers a build's steps with.
type Answers struct {
	// Plan is the answer of the plan step, and Units each unit of it, by name.
	Plan  json.RawMessage            `json:"plan"`
	Units map[string]json.RawMessage `json:"units"`
	Graph string                     `json:"graph"`
}

// Step answers one step of a build, as `forma build-step <step> <project>
// ...` would when all goes well. file holds the Answers.
func Step(file string, args []string, out io.Writer) error {
	if len(args) < 2 || args[0] != "build-step" {
		return fmt.Errorf("the dry run stands in for forma build-step alone, not %q", strings.Join(args, " "))
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var a Answers
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	flag := func(name string) string {
		for i := 2; i+1 < len(args); i++ {
			if args[i] == name {
				return args[i+1]
			}
		}
		return ""
	}
	unit := flag("--unit")
	const commit = "0000000000000000000000000000000000000000"
	var answer any
	switch args[1] {
	case "plan":
		answer = a.Plan
	case "unit":
		u, ok := a.Units[unit]
		if !ok {
			return fmt.Errorf("the plan has no unit %q", unit)
		}
		answer = map[string]any{"unit": u, "spec": "", "graph": a.Graph}
	case "prepare":
		answer = map[string]any{"unit": unit, "worktree": "", "tip": commit}
	case "look":
		task := `{"task":"build"}`
		for _, each := range args {
			if each == "--judge" {
				task = `{"task":"judge"}`
			}
		}
		answer = map[string]any{"task": task, "given": []any{}}
	case "write":
		answer = map[string]any{"not_written": []any{}}
	case "take":
		answer = map[string]any{"unit": unit, "tree": commit, "base": commit, "files": []string{"stand-in"}}
	case "check":
		answer = map[string]any{"unit": unit, "tree": commit, "checked": commit, "results": []any{}}
	case "settle":
		answer = map[string]any{"passed": true, "results": []any{}}
	case "commit":
		answer = map[string]any{"commit": commit, "already": false}
	case "record", "clean":
		answer = map[string]any{}
	default:
		return fmt.Errorf("the dry run knows no build step %q: this forma is newer than lgts knows", args[1])
	}
	return json.NewEncoder(out).Encode(answer)
}
