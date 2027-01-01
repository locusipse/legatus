// Package standin stands in for the programs a run calls, where nothing must
// be called: `claude`, for the rehearsal of a build and for the tests of the
// workflows, and the steps of a build, for the rehearsal. It reads no
// repository, writes nothing and calls no model.
package standin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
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
	case "review":
		return Result(out, map[string]any{"read": none, "findings": none}, 0)
	case "check", "question":
		is := "gap"
		if x.Task == "check" {
			is = "conflict"
		}
		return Result(out, map[string]any{"read": none, "is": is, "unit": "", "quote": "", "plan": "", "question": "What is meant?",
			"options": []string{"Say so."}, "recommend": 1, "undo": "cheap", "edits": none, "why": ""}, 0)
	case "answers":
		return Result(out, map[string]any{"edits": none, "why": ""}, 0)
	case "patch":
		return Result(out, map[string]any{"read": none, "write": none, "delete": none, "wrong": ""}, 0)
	case "gives":
		return Result(out, map[string]any{"changed": "yes", "why": ""}, 0)
	}
	return fmt.Errorf("a build has no task %q", x.Task)
}

// Step answers one step of a build, as `lgs step <name>` would when all goes
// well. plan holds what build-plan answers, and in the step's input.
func Step(plan string, args []string, in io.Reader, out io.Writer) error {
	if len(args) != 2 || args[0] != "step" {
		return fmt.Errorf("the rehearsal stands in for the steps of a build alone, not %q", strings.Join(args, " "))
	}
	data, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	var x struct {
		Unit  string `json:"unit"`
		Judge bool   `json:"judge"`
		Patch bool   `json:"patch"`
		// Of the review: how often the branch was reviewed, this one included. Of
		// the answers: how often they were asked for.
		Round    int               `json:"round"`
		Findings []json.RawMessage `json:"findings"`
	}
	if err := json.Unmarshal(data, &x); err != nil {
		return err
	}
	const commit = "0000000000000000000000000000000000000000"
	none := []any{}
	var answer any
	switch args[1] {
	case "build-plan":
		b, err := os.ReadFile(plan)
		if err != nil {
			return err
		}
		answer = json.RawMessage(b)
	case "build-rehearse":
		answer = map[string]any{"ok": true, "said": ""}
	case "build-unit":
		// A judged eval, so that the judge's turn is taken too.
		answer = map[string]any{"unit": x.Unit, "evals": []any{map[string]any{"id": "rehearsal", "method": "judge"}}}
	case "build-look":
		task := `{"task":"build"}`
		if x.Patch {
			task = `{"task":"patch"}`
		}
		if x.Judge {
			task = `{"task":"judge"}`
		}
		answer = map[string]any{"task": task, "given": none}
	case "build-write":
		answer = map[string]any{"not_written": none}
	case "build-take":
		answer = map[string]any{"tree": commit, "base": commit, "files": []string{"stand-in"}, "run": []string{"rehearsal"}}
	// A command that the run starts itself, as it does a project's: it is this
	// program, in the work folder.
	case "build-copy":
		answer = map[string]any{"dir": "", "cwd": ".", "commit": commit, "checked": commit, "commands": []any{
			map[string]any{"argv": []string{"lgs", "step", "rehearsed-command"}, "program": "lgs", "deadline_ms": 60000}}}
	case "rehearsed-command", "build-remove":
		answer = map[string]any{}
	case "build-results":
		answer = map[string]any{"results": none}
	case "build-check":
		answer = map[string]any{"checked": commit, "results": none}
	case "build-settle":
		answer = map[string]any{"passed": true, "results": none}
	case "build-commit":
		answer = map[string]any{"commit": commit, "already": false}
	case "build-record":
		answer = map[string]any{"pass": 0, "fail": 0, "skip": 0, "built": none, "broken": none}
	case "review-scope":
		answer = map[string]any{"scope": []any{map[string]any{"repository": "rehearsal", "from": commit, "tip": commit}},
			"tips": map[string]any{"rehearsal": commit}, "turns": 1}
	case "review-look":
		answer = map[string]any{"task": `{"task":"review"}`}
	case "review-sort":
		// One finding between units and one about the design are looked at again.
		found := func(title string) any {
			return map[string]any{"units": none, "blocking": true, "title": title, "detail": "", "evidence": none, "quote": "", "plan": ""}
		}
		look := func(i int, task string) any { return map[string]any{"index": i, "task": task, "read": none} }
		answer = map[string]any{"findings": []any{found("check"), found("question")}, "looks_left": 0, "turns": 1,
			"looks": []any{look(0, "check"), look(1, "question")}}
	case "review-check":
		var f struct {
			Title string `json:"title"`
		}
		if len(x.Findings) != 1 || json.Unmarshal(x.Findings[0], &f) != nil {
			return errors.New("a second look is at one finding")
		}
		answer = map[string]any{"task": `{"task":"` + f.Title + `"}`}
	case "review-settle":
		// The first review of the rehearsal finds something, so that a patch, what
		// requires it and the review after are gone through.
		fix := none
		if x.Round == 1 {
			if fix, err = rehearsedFix(plan); err != nil {
				return err
			}
		}
		answer = map[string]any{"findings": none, "not_shown": none, "lines": none, "ready": true, "why": "",
			"units": none, "fix": fix, "waits": none, "open": none, "cut": 0, "evals_open": false}
	case "build-steer":
		answer = map[string]any{"why": "", "folder": "", "decided": []string{"stand-in"}, "waiting": []any{map[string]any{"name": "stand-in", "kind": "question",
			"units": none, "says": "", "how": none}}}
	case "build-answers":
		// Answered questions are there once, and followed after that.
		answer = map[string]any{"questions": 0}
		if x.Round == 1 {
			answer = map[string]any{"questions": 1, "digest": "stand-in", "by_hand": "", "waiting": []any{map[string]any{"name": "stand-in", "hand": "", "draft": true}}, "task": map[string]any{"questions": none, "nodes": none}}
		}
	case "build-draft":
		answer = map[string]any{"ok": true, "refused": "", "stale": false, "summary": "stand-in"}
	case "build-follow":
		answer = map[string]any{"applied": true, "why": "", "note": ""}
	case "build-gives":
		answer = map[string]any{"task": `{"task":"gives"}`, "left_out": false}
	case "build-say":
		answer = map[string]any{"why": ""}
	case "build-prepare", "build-clean":
		answer = map[string]any{}
	default:
		return fmt.Errorf("the rehearsal knows no step %q", args[1])
	}
	return json.NewEncoder(out).Encode(answer)
}

// rehearsedFix is the units a rehearsal patches: a unit of the plan, and one
// that requires it where there is one.
func rehearsedFix(plan string) ([]any, error) {
	data, err := os.ReadFile(plan)
	if err != nil {
		return nil, err
	}
	type planned struct {
		Unit       string   `json:"unit"`
		Repository string   `json:"repository"`
		Waits      []string `json:"waits"`
	}
	var p struct {
		Stages [][][]planned `json:"stages"`
		Only   []string      `json:"only"`
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	var all []planned
	for _, stage := range p.Stages {
		for _, batch := range stage {
			all = append(all, batch...)
		}
	}
	if len(all) == 0 {
		for _, name := range p.Only {
			all = append(all, planned{Unit: name})
		}
	}
	if len(all) == 0 {
		return []any{}, nil
	}
	const commit = "0000000000000000000000000000000000000000"
	unit := func(u planned, waits []string, required bool, findings ...any) []any {
		if findings == nil {
			findings = []any{}
		}
		return []any{map[string]any{"unit": u.Unit, "repository": u.Repository, "base": commit, "was": commit,
			"waits": waits, "required": required, "findings": findings, "typical_usd": 0}}
	}
	finding := map[string]any{"title": "stand-in", "detail": "", "quote": "", "plan": "", "evidence": []any{}}
	at := slices.IndexFunc(all, func(u planned) bool { return len(u.Waits) > 0 })
	if at < 0 {
		return []any{unit(all[0], []string{}, false, finding)}, nil
	}
	first := all[at].Waits[0]
	of := slices.IndexFunc(all, func(u planned) bool { return u.Unit == first })
	return []any{unit(all[of], []string{}, true, finding), unit(all[at], []string{first}, false)}, nil
}
