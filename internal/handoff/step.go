package handoff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/tool"
)

// maxStepInput is what centurion.check@1 gives a command on stdin.
const maxStepInput = 1 << 20

// stepInput is what the steps of a run are given.
type stepInput struct {
	Project string  `json:"project"`
	Node    string  `json:"node"`
	Total   float64 `json:"max_cost_usd"`
	Digest  string  `json:"digest"`
	Graph   string  `json:"graph"`
	Part    string  `json:"part"` // one of Planned.Parts
}

// Planned is what handoff-plan answers.
type Planned struct {
	// Why says why there is nothing to approve.
	Why     string `json:"why,omitempty"`
	Nothing bool   `json:"nothing,omitempty"`
	Digest  string `json:"digest"`
	Builds  int    `json:"builds"`
	Units   int    `json:"units"`
	Head    string `json:"head"`
	Tail    string `json:"tail"`
	Graph   string `json:"graph"`
	// Parts are the builds, each as the dry run of it is told: it asks forma
	// for that build's plan alone.
	Parts []string `json:"parts"`
}

// Tried is what handoff-dry answers.
type Tried struct {
	OK    bool   `json:"ok"`
	Why   string `json:"why,omitempty"`
	Waves int    `json:"waves"`
}

// Kept is what handoff-approve answers.
type Kept struct {
	OK      bool   `json:"ok"`
	Why     string `json:"why,omitempty"`
	Summary string `json:"summary,omitempty"`
}

var errChanged = errors.New("the graph or the repositories changed since the plan was made; nothing is built. Run lgts handoff again")

// current reads the cluster and plans it, only when it is green.
func (t Tools) current(ctx context.Context, x stepInput) (links.Project, Plan, error) {
	p, err := t.Find(ctx, x.Project)
	if err != nil {
		return p, Plan{}, err
	}
	g, err := t.Green(ctx, p, x.Node)
	if err != nil {
		return p, Plan{}, err
	}
	if !g.Green {
		return p, Plan{}, errors.New("the cluster is not green any more")
	}
	plan, err := t.Make(ctx, p, g, x.Total)
	return p, plan, err
}

// try runs one build of the plan against stand-ins. The cluster must be green
// and the graph the one planned; the other builds are not planned again.
func (t Tools) try(ctx context.Context, x stepInput) Tried {
	fail := func(err error) Tried { return Tried{Why: tool.Line(err.Error(), maxText)} }
	var b Build
	if err := json.Unmarshal([]byte(x.Part), &b); err != nil {
		return fail(err)
	}
	p, err := t.Find(ctx, x.Project)
	if err != nil {
		return fail(err)
	}
	g, err := t.Green(ctx, p, x.Node)
	if err != nil {
		return fail(err)
	}
	if !g.Green || g.Graph != x.Graph {
		return fail(errChanged)
	}
	a, err := t.Plan(ctx, p.ID, b.Node)
	if err == nil {
		err = a.Refusal()
	}
	if err != nil {
		return fail(err)
	}
	units := b.Units
	b.take(a, func(u *Unit) bool { return slices.Contains(units, u.Name) })
	if a.Graph != x.Graph || len(b.Units) != len(units) {
		return fail(errChanged)
	}
	return t.dry(Plan{Project: p, Graph: x.Graph}, b)
}

// Step runs one step of a run: it reads a JSON object from in and writes one
// to out. The workflow legatus/handoff is the only caller.
func (t Tools) Step(ctx context.Context, name string, in io.Reader, out io.Writer) error {
	data, err := io.ReadAll(io.LimitReader(in, maxStepInput))
	if err != nil {
		return err
	}
	var x stepInput
	if err := json.Unmarshal(data, &x); err != nil {
		return err
	}
	var answer any
	switch name {
	case "handoff-plan":
		_, plan, err := t.current(ctx, x)
		a := Planned{}
		switch {
		case err != nil:
			a.Why = tool.Line(err.Error(), maxText)
		case len(plan.Builds) == 0:
			a.Nothing, a.Why = true, fmt.Sprintf("%d units are built and current", plan.Built)
		default:
			a = Planned{Digest: plan.Digest(), Builds: len(plan.Builds), Units: plan.Units(), Head: plan.Head(), Tail: plan.Tail(), Graph: plan.Graph}
			for _, b := range plan.Builds {
				part, err := json.Marshal(b)
				if err != nil {
					return err
				}
				a.Parts = append(a.Parts, string(part))
			}
		}
		answer = a
	case "handoff-dry":
		answer = t.try(ctx, x)
	case "handoff-approve":
		p, plan, err := t.current(ctx, x)
		switch {
		case err != nil:
			answer = Kept{Why: tool.Line(err.Error(), maxText)}
		case plan.Digest() != x.Digest:
			answer = Kept{Why: errChanged.Error()}
		default:
			record := Record{Approval: tool.Random(), Project: p.ID, Node: plan.Node.ID, Name: plan.Node.Name, Graph: plan.Graph, Total: x.Total, Builds: plan.Builds}
			if err := t.Save(record); err != nil {
				return err
			}
			answer = Kept{OK: true, Summary: fmt.Sprintf("Approved: %d units in %d builds. 'lgts handoff' goes on in your terminal with forma build; if it does not, run it again.", plan.Units(), len(plan.Builds))}
		}
	default:
		return fmt.Errorf("there is no step %q", name)
	}
	return json.NewEncoder(out).Encode(answer)
}
