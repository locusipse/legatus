package build

// What is asked of forma, through its command line: `forma units` for the
// design and what is built of it, `forma green` for what may be built and
// `forma results` for what was found. Nothing else of forma's is read.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/tool"
)

// Tools are the programs the work asks.
type Tools struct {
	Forma     string
	Centurion string // needed for the rehearsal alone
	Self      string // the running lgs, which is the stand-ins of the rehearsal
	Home      string // the Legatus home
}

// Find resolves a project's ID or name, or "" for the current directory's.
func (t Tools) Find(ctx context.Context, ref string) (links.Project, error) {
	return links.Tools{Forma: t.Forma, Home: t.Home}.Find(ctx, ref)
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

// maxText is how much of a text of another tool's is shown on a line.
const maxText = 600

// Repository is a repository of a project, as `forma units` gives it.
type Repository struct {
	Name string `json:"name"`
	Path string `json:"path"` // "" when it is not on this machine
	Head string `json:"head"`
	Base string `json:"base"` // the commit a build starts from
	From string `json:"from"` // the build branch that commit is of
	Left string `json:"left"` // a build branch that is not merged and not gone on from
	Last int    `json:"last"` // the highest number of a build branch
}

// Loaded is the results forma holds now.
type Loaded struct {
	Forma   string   `json:"forma"`
	Version int      `json:"version"`
	Graph   string   `json:"graph"`
	Runner  string   `json:"runner"`
	Results []Result `json:"results"`
}

// Answer is what `forma units` answers: the units, or a refusal.
type Answer struct {
	Forma   string `json:"forma"`
	Version int    `json:"version"`
	Refused string `json:"refused"`
	Why     string `json:"why"`
	Project struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Folder string `json:"folder"`
	} `json:"project"`
	Graph        string       `json:"graph"`
	Committed    bool         `json:"committed"`
	Repositories []Repository `json:"repositories"`
	Units        []*Unit      `json:"units"` // in the order of the plan
	Selected     []string     `json:"selected"`
	Unowned      []string     `json:"unowned"`
	Results      *Loaded      `json:"results"`
}

// parseAnswer reads an answer of `forma units`. Names that become paths here
// are checked.
func parseAnswer(data []byte) (Answer, error) {
	var a Answer
	bad := errors.New("forma units: unrecognized answer; run 'lgs update'")
	if json.Unmarshal(data, &a) != nil || a.Forma != "units" || a.Version != 1 {
		return a, bad
	}
	if a.Refused != "" {
		return a, nil
	}
	if a.Graph == "" || !plainName(a.Project.ID) || slices.ContainsFunc(a.Units, func(u *Unit) bool { return u == nil || !plainName(u.Unit) }) {
		return a, bad
	}
	return a, nil
}

// Units asks forma for a project's units.
func (t Tools) Units(ctx context.Context, project, node, spec string, at map[string]string) (Answer, error) {
	args := []string{"units"}
	if node != "" {
		args = append(args, "--node", node)
	}
	for _, name := range slices.Sorted(maps.Keys(at)) {
		args = append(args, "--at", name+"="+at[name])
	}
	if spec != "" {
		args = append(args, "--spec", spec)
	}
	out, err := tool.Run(ctx, nil, t.Forma, append(args, project)...)
	a, bad := parseAnswer(out)
	if bad != nil && err != nil {
		bad = fmt.Errorf("forma units: %s", tool.Line(err.Error(), maxText))
	}
	return a, bad
}

// results gives forma the results, as `forma results` takes them.
func (t Tools) results(ctx context.Context, folder string, r Loaded) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "lgs-results-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	_, err = tool.Run(ctx, nil, t.Forma, "results", folder, f.Name())
	return err
}

// Node is a node of a graph.
type Node struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Green is what `forma green` says of a node, or of the whole project.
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

// Green asks forma whether the node and all under it is ready to be built; ""
// asks for the whole project.
func (t Tools) Green(ctx context.Context, folder, node string) (Green, error) {
	var g Green
	args := []string{"green", "--json", folder}
	if node != "" {
		args = append(args, node)
	}
	err := t.ask(ctx, &g, args...)
	if err == nil && g.Green && g.Graph == "" {
		err = errors.New("forma green: unrecognized answer; run 'lgs update'")
	}
	return g, err
}

// maxLacking is how many of the things a node lacks are named.
const maxLacking = 20

// Lacking words what a node that is not green lacks, a line each, as forma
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

// NotGreen says why nothing is built of a node that is not green.
func (g Green) NotGreen(node, project string) string {
	what := "the project " + tool.Quoted(project)
	if node != "" {
		what = tool.Quoted(node) + " of " + what
	}
	return what + " is not green, so nothing is built. What is open:\n  " + strings.Join(g.Lacking(), "\n  ") +
		"\nIt is decided in Forma's queue: run 'forma' on the project, which shows it."
}

// Current is how many of the selected units are built and current, and whether
// all are.
func (a Answer) Current() (done int, all bool) {
	for _, u := range a.Units {
		if slices.Contains(a.Selected, u.Unit) && u.Built.holds() {
			done++
		}
	}
	return done, done == len(a.Selected)
}
