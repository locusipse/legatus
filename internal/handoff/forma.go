// Package handoff hands a cluster of a project's graph over to be built: it
// asks forma whether the cluster is green and what a build of it would do,
// splits it into the builds forma takes, estimates them, runs forma's build
// against stand-ins and keeps what a person approved. It writes nothing of a
// project or a repository; `forma build` does the work.
//
// It asks forma through `green`, `build-step`, `query` and `workflows`, and
// centurion through its command line. git is used for one thing no command of
// forma does: the sizes of a repository's files, for the estimate.
package handoff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/tool"
)

// Tools are the programs the work asks.
type Tools struct {
	Forma     string
	Centurion string // needed for the dry run alone
	Self      string // the running lgts, which is the stand-ins of the dry run
	Home      string // the Legatus home
}

func (t Tools) links() links.Tools { return links.Tools{Forma: t.Forma, Home: t.Home} }

// Find resolves a project's ID or name, or "" for the current directory's.
func (t Tools) Find(ctx context.Context, ref string) (links.Project, error) {
	return t.links().Find(ctx, ref)
}

// ask runs a forma command that answers in JSON, and takes an answer it gave
// with an exit code that is not zero.
func (t Tools) ask(ctx context.Context, into any, args ...string) error {
	out, err := tool.Run(ctx, nil, t.Forma, args...)
	if json.Unmarshal(out, into) != nil {
		if err == nil {
			err = errors.New("unrecognized answer")
		}
		return fmt.Errorf("forma %s: %s", args[0], tool.Line(err.Error(), maxText))
	}
	return nil
}

// maxText is how much of a text of forma's is shown on a line.
const maxText = 600

// Node is a node of a graph.
type Node struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Green is what `forma green` says of a cluster.
type Green struct {
	Green   bool   `json:"green"`
	Graph   string `json:"graph"`
	Node    *Node  `json:"node"`
	Missing struct {
		Errors []string `json:"errors"`
		Gaps   []struct {
			File    string `json:"file"`
			Line    int    `json:"line"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"gaps"`
		Records []Node `json:"records"`
		Specs   []struct {
			Path  string `json:"path"`
			State string `json:"state"`
		} `json:"specs"`
	} `json:"missing"`
}

// Green asks forma whether the node and all under it is ready to be built.
func (t Tools) Green(ctx context.Context, p links.Project, node string) (Green, error) {
	var g Green
	err := t.ask(ctx, &g, "green", "--json", p.Folder, node)
	if err == nil && g.Green && (g.Node == nil || g.Graph == "") {
		err = errors.New("forma green: unrecognized answer")
	}
	return g, err
}

// maxLacking is how many of the things a cluster lacks are named.
const maxLacking = 20

// Lacking words what a cluster that is not green lacks, a line each, as forma
// green does.
func (g Green) Lacking() []string {
	var out []string
	add := func(format string, a ...any) { out = append(out, tool.Line(fmt.Sprintf(format, a...), maxText)) }
	m := g.Missing
	for _, e := range m.Errors {
		add("%s", e)
	}
	for _, x := range m.Gaps {
		add("gap: %s:%d: %s [%s]", x.File, x.Line, x.Message, x.Code)
	}
	for _, q := range m.Records {
		add("open %s: %s", q.Kind, q.Name)
	}
	for _, s := range m.Specs {
		add("spec %s: %s (forma spec)", s.State, s.Path)
	}
	if n := len(out) - maxLacking; n > 0 {
		out = append(out[:maxLacking], fmt.Sprintf("and %d more", n))
	}
	return out
}

// Eval is an eval of a unit, as far as lgts reads it.
type Eval struct {
	Method string `json:"method"`
}

// Unit is a unit of a build plan.
type Unit struct {
	Name       string   `json:"unit"`
	ID         string   `json:"id"`
	Repository string   `json:"repository"`
	Path       string   `json:"path"`
	Waits      []string `json:"waits"`
	Evals      []Eval   `json:"evals"`
	// raw is the unit as forma gave it.
	raw json.RawMessage
}

// Repository is a repository a build writes a branch in.
type Repository struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Base string `json:"base"`
	From string `json:"from"` // the build branch the base is of
	Left string `json:"left"` // a build branch that is not merged and not gone on from
}

// Answer is what `forma build-step plan` answers: a plan, or a refusal.
type Answer struct {
	Refused      string       `json:"refused"`
	Why          string       `json:"why"`
	Graph        string       `json:"graph"`
	Branch       string       `json:"branch"`
	Repositories []Repository `json:"repositories"`
	Built        []string     `json:"built"`
	Waves        [][]*Unit    `json:"-"`
	raw          map[string]json.RawMessage
}

// The refusals of a plan that lgts acts on.
const (
	tooLarge = "too-large" // the node has more than one build can show
	noUnit   = "node"      // the node has nothing to build
)

// Units are the units of the plan, in the order of their waves.
func (a Answer) Units() []*Unit { return slices.Concat(a.Waves...) }

// Refusal is the refusal as an error, or nil.
func (a Answer) Refusal() error {
	if a.Refused == "" {
		return nil
	}
	return errors.New(tool.Line(a.Why, maxText))
}

// Plan asks forma what a build of the node would do. It writes nothing.
func (t Tools) Plan(ctx context.Context, project, node string) (Answer, error) {
	var a Answer
	var raw map[string]json.RawMessage
	if err := t.ask(ctx, &raw, "build-step", "plan", project, "--node", node); err != nil {
		return a, err
	}
	data, err := json.Marshal(raw)
	if err == nil {
		err = json.Unmarshal(data, &a)
	}
	var waves [][]json.RawMessage
	if err == nil && a.Refused == "" {
		err = json.Unmarshal(raw["waves"], &waves)
	}
	for _, wave := range waves {
		var units []*Unit
		for _, data := range wave {
			u := &Unit{raw: data}
			if err == nil {
				err = json.Unmarshal(data, u)
			}
			units = append(units, u)
		}
		a.Waves = append(a.Waves, units)
	}
	if err != nil || a.Refused == "" && (a.Graph == "" || a.Branch == "") {
		return a, errors.New("forma build-step plan: unrecognized answer")
	}
	a.raw = raw
	return a, nil
}

// children are the nodes under a node.
func (t Tools) children(ctx context.Context, p links.Project, node string) ([]Node, error) {
	var x struct {
		Children []Node `json:"children"`
	}
	err := t.ask(ctx, &x, "query", p.Folder, "node", node)
	return x.Children, err
}

// spec is the size of the spec of a unit.
func (t Tools) spec(ctx context.Context, project, unit, graph string) (int, error) {
	var x struct {
		Refused string `json:"refused"`
		Why     string `json:"why"`
		Spec    string `json:"spec"`
	}
	if err := t.ask(ctx, &x, "build-step", "unit", project, "--unit", unit, "--graph", graph); err != nil {
		return 0, err
	}
	if x.Refused != "" {
		return 0, errors.New(tool.Line(x.Why, maxText))
	}
	return len(x.Spec), nil
}
