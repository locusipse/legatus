package onboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/tool"
)

// maxStepInput is what centurion.check@1 gives a command on stdin.
const maxStepInput = 1 << 20

// Proposal is what onboard-check and onboard-select are given.
type Proposal struct {
	Folder string          `json:"folder"`
	Digest string          `json:"digest"`
	Reply  json.RawMessage `json:"reply"`
	Words  string          `json:"words"`
	Limits
}

// ReadAnswer is what onboard-read answers.
type ReadAnswer struct {
	// Nothing says why there is nothing to propose.
	Nothing string `json:"nothing,omitempty"`
	Digest  string `json:"digest"`
	Task    string `json:"task"`
	// Resume is the rest of a plan that was approved and not carried out
	// whole: it is shown again with no model turn.
	Resume *Reply   `json:"resume,omitempty"`
	Notes  []string `json:"notes"`
}

// Checked is what onboard-check answers.
type Checked struct {
	OK       bool     `json:"ok"`
	Refused  string   `json:"refused,omitempty"`
	Stale    bool     `json:"stale,omitempty"` // read again
	Pages    []string `json:"pages"`
	Question string   `json:"question,omitempty"`
}

// Selected is what onboard-select answers.
type Selected struct {
	OK      bool   `json:"ok"`
	Refused string `json:"refused,omitempty"`
	Stale   bool   `json:"stale,omitempty"`
	Choice
}

// Step runs one step of a run: it reads a JSON object from in and writes one
// to out. The workflow legatus/onboard is the only caller.
func (t Tools) Step(ctx context.Context, name string, in io.Reader, out io.Writer) error {
	input, err := io.ReadAll(io.LimitReader(in, maxStepInput))
	if err != nil {
		return err
	}
	var answer any
	switch name {
	case "onboard-read":
		var x struct {
			Folder string `json:"folder"`
		}
		if err = json.Unmarshal(input, &x); err == nil {
			answer, err = t.read(ctx, x.Folder)
		}
	case "onboard-check", "onboard-select":
		var x Proposal
		if err = json.Unmarshal(input, &x); err != nil {
			break
		}
		if name == "onboard-check" {
			answer, err = t.check(ctx, x)
		} else {
			answer, err = t.choose(ctx, x)
		}
	case "onboard-apply":
		var x Approved
		if err = json.Unmarshal(input, &x); err == nil {
			answer, err = t.Apply(ctx, x)
		}
	default:
		return fmt.Errorf("there is no step %q", name)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(answer)
}

func (t Tools) read(ctx context.Context, folder string) (ReadAnswer, error) {
	if err := t.waitForLeft(ctx, folder); err != nil {
		return ReadAnswer{}, err
	}
	f, err := t.Facts(ctx, folder)
	if err != nil {
		return ReadAnswer{}, err
	}
	task, notes := f.Task()
	out := ReadAnswer{Digest: f.Digest(), Task: task, Notes: append(append([]string{}, f.Skipped...), notes...)}
	if fresh, _ := f.New(); len(fresh) == 0 {
		out.Nothing = "every repository is already in a project"
		out.Task = ""
		return out, nil
	}
	record, err := t.Load(folder)
	if err != nil {
		return out, err
	}
	out.Resume = f.resume(record)
	return out, nil
}

// waitForLeft waits, when the folder's approved plan is not carried out whole, for
// what still changes projects: a step that was killed may leave a command of
// forma that goes on making one and holds the lock, and what is read before
// its end is stale once the person has answered.
func (t Tools) waitForLeft(ctx context.Context, folder string) error {
	record, err := t.Load(folder)
	if err != nil || record.Asked == "" || record.Done {
		return err
	}
	err = tool.WaitFree(ctx, t.lockFile(), readWaits)
	if errors.Is(err, tool.ErrLocked) {
		return errors.New("another change to projects has not ended, so the folder was not read and nothing was changed: run 'lgs .' again when it has")
	}
	return err
}

// resume is the reply that carries out the rest of a recorded plan, or nil
// when the plan does not cover every repository that is in no project.
func (f *Facts) resume(record Record) *Reply {
	if record.Asked == "" {
		return nil
	}
	fresh, _ := f.New()
	want := map[string]bool{}
	for _, r := range fresh {
		want[r.Path] = true
	}
	reply := Reply{Projects: []Proposed{}, Requires: []Judged{}}
	left := len(fresh)
	for _, p := range record.Plan.Projects {
		out := Proposed{Name: p.Name, Why: p.Why, Existing: p.Existing}
		for _, m := range p.Members {
			if want[m.Path] {
				out.Repositories = append(out.Repositories, m.Path)
				left--
			}
		}
		if len(out.Repositories) == 0 {
			continue
		}
		// One that the plan began to make. A project of the same name that
		// holds none of it is another's.
		if slices.ContainsFunc(p.Members, func(m Member) bool {
			r := f.Repository(m.Path)
			return r != nil && r.Held != nil && r.Held.Name == p.Name
		}) {
			out.Existing = true
		}
		reply.Projects = append(reply.Projects, out)
	}
	if left > 0 || len(reply.Projects) == 0 {
		return nil
	}
	for _, l := range record.Plan.Links {
		if l.Judged != "" {
			reply.Requires = append(reply.Requires, Judged{l.From, l.To, l.Judged})
		}
	}
	// A requirement of a project that is in neither would be refused.
	reply.Requires = slices.DeleteFunc(reply.Requires, func(j Judged) bool {
		known := func(name string) bool {
			return slices.ContainsFunc(reply.Projects, func(p Proposed) bool { return p.Name == name }) ||
				slices.ContainsFunc(f.Projects, func(p Project) bool { return p.Name == name })
		}
		return !known(j.From) || !known(j.To)
	})
	return &reply
}

// plan reads the folder again and makes the plan of the proposal.
func (t Tools) plan(ctx context.Context, x Proposal) (f *Facts, plan Plan, refused string, stale bool, err error) {
	if f, err = t.Facts(ctx, x.Folder); err != nil {
		return
	}
	if f.Digest() != x.Digest {
		return f, plan, "the repositories or the projects changed", true, nil
	}
	reply, bad := ParseReply(x.Reply)
	if bad == nil {
		plan, bad = f.Plan(reply)
	}
	if bad != nil {
		refused = bad.Error()
	}
	return
}

func (t Tools) check(ctx context.Context, x Proposal) (Checked, error) {
	f, plan, refused, stale, err := t.plan(ctx, x)
	if err != nil || refused != "" {
		return Checked{Refused: refused, Stale: stale, Pages: []string{}}, err
	}
	record, err := t.Load(x.Folder)
	if err != nil {
		return Checked{Pages: []string{}}, err
	}
	question := Question(plan, x.Limits) + stillChosen(record.Extract)
	return Checked{OK: true, Pages: f.Pages(plan, x.Limits), Question: question}, nil
}

// stillChosen says which extractions an earlier answer chose and have not
// started.
func stillChosen(list []Extraction) string {
	var names []string
	more := 0
	for _, e := range list {
		switch {
		case e.State != Pending:
		case len(names) == 20:
			more++
		default:
			names = append(names, tool.Quoted(e.Name))
		}
	}
	if len(names) == 0 {
		return ""
	}
	text := "\n\nChosen before and not started, and still chosen whatever you answer: " + strings.Join(names, ", ")
	if more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return text + ". They share the limit."
}

func (t Tools) choose(ctx context.Context, x Proposal) (Selected, error) {
	_, plan, refused, stale, err := t.plan(ctx, x)
	if err != nil || refused != "" {
		return Selected{Refused: refused, Stale: stale}, err
	}
	choice, bad := Select(plan, x.Words, x.Limits)
	if bad != nil {
		return Selected{Refused: bad.Error()}, nil
	}
	return Selected{OK: true, Choice: choice}, nil
}
