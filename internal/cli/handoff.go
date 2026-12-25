package cli

// `lgts handoff` hands a green cluster of a graph over to be built: a run
// plans it, tries it against stand-ins and stops for the person, and forma
// build then does the work in this terminal.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/locusipse/legatus/internal/handoff"
	"github.com/locusipse/legatus/internal/route"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

const (
	handoffWork = "legatus/handoff"
	// mostTotal bounds --max-cost: each build takes at most handoff.MostUSD.
	mostTotal = 100 * handoff.MostUSD
)

type handoffArgs struct {
	Node    *string
	Project *string
	MaxCost *string
}

// needHandoff are the commands of the tools the work uses: an older one
// refuses them.
var needHandoff = []run.Need{
	{Tool: "forma", Args: []string{"green", "-h"}},
	{Tool: "forma", Args: []string{"build", "-h"}},
	{Tool: "forma", Args: []string{"build-step", "-h"}},
	{Tool: "forma", Args: []string{"workflows", "-h"}},
	{Tool: "centurion", Args: []string{"delivery", "start", "--help"}},
}

// handoffTools finds the programs the work asks.
func handoffTools() (handoff.Tools, error) {
	self, dir, err := locate()
	if err != nil {
		return handoff.Tools{}, err
	}
	t := handoff.Tools{Self: self, Home: dir}
	for name, into := range map[string]*string{"forma": &t.Forma, "centurion": &t.Centurion} {
		if *into, err = route.Find(dir, self, name); err != nil {
			return t, &run.Error{Code: run.ExitNoTool, Message: err.Error()}
		}
	}
	return t, nil
}

func (a *app) handoffStep(ctx context.Context, name string) error {
	t, err := handoffTools()
	if err != nil {
		return err
	}
	return t.Step(ctx, name, os.Stdin, a.stdout)
}

func (a *app) handoff(ctx context.Context, args *handoffArgs) error {
	total := 0.0
	if args.MaxCost != nil {
		v, err := usd(*args.MaxCost, mostTotal)
		if err != nil {
			return err
		}
		total = v
	}
	if args.Node == nil || *args.Node == "" {
		return fmt.Errorf("%w: name a node or cluster of the graph: lgts handoff <node>. 'lgts forma query <project folder> status' "+
			"lists the nodes, and 'lgts forma green <project folder> <node>' says whether one is ready", errUsage)
	}
	c, err := a.work()
	if err != nil {
		return err
	}
	if err := c.Check(ctx, needHandoff); err != nil {
		return err
	}
	t, err := handoffTools()
	if err != nil {
		return err
	}
	ref := ""
	if args.Project != nil {
		ref = *args.Project
	}
	p, err := t.Find(ctx, ref)
	if err != nil {
		return err
	}
	g, err := t.Green(ctx, p, *args.Node)
	if err != nil {
		return err
	}
	if !g.Green {
		name := tool.Quoted(*args.Node)
		fmt.Fprintf(a.stdout, "%s is not green:\n", name)
		for _, line := range g.Lacking() {
			fmt.Fprintln(a.stdout, "  "+line)
		}
		node := *args.Node
		if g.Node != nil {
			node = g.Node.ID
		}
		fmt.Fprintf(a.stdout, "To see more: lgts forma green %s %s\n", shellWord(p.Folder), shellWord(node))
		return errors.New("only a green cluster is handed over; nothing was started or changed")
	}
	before, err := t.Load(p.ID, g.Node.ID)
	if err != nil {
		return err
	}
	if before.Approval != "" && !before.Done {
		if before.Graph != g.Graph {
			a.say("the graph changed since the plan you approved: it is planned again. What was built stays on its branch")
		} else {
			open, err := a.unbuilt(ctx, t, before)
			if err != nil {
				return err
			}
			limit := 0.0
			for _, i := range open {
				limit += before.Builds[i].MaxUSD
			}
			switch {
			case len(open) == 0:
				before.Done = true
				if err := t.Save(before); err != nil {
					return err
				}
				a.say("there is nothing to build: all that you approved is built; no repository was changed")
				return nil
			// A higher limit is a new approval. One asked for before, which the
			// limit of a build held down, is not.
			case total > before.Total && total > limit:
				a.say("--max-cost %.2f is above the limit you approved for what is left: it is planned again for your approval. What was built stays on its branch", total)
			default:
				if total > limit {
					a.say("--max-cost %.2f does not raise the limit: %.2f USD was approved for what is left, out of %.2f in all. "+
						"One above %.2f is planned again for your approval", total, limit, before.Total, before.Total)
				}
				if total > 0 {
					limit = math.Min(limit, total)
				}
				a.say("you approved a plan for this before and it is not all built: going on with it. "+
					"Each build started again has its limit again: at most %.2f USD more, on top of what was spent before. "+
					"forma asks before anything is written", limit)
				return a.build(ctx, t, before, open, total)
			}
		}
	}
	// With nothing to build there is no run.
	answer, err := t.Plan(ctx, p.ID, g.Node.ID)
	if err != nil {
		return err
	}
	switch {
	case answer.Refused == "" && len(answer.Units()) == 0:
		a.say("there is nothing to build: %d units are built and current; nothing was changed", len(answer.Built))
		return nil
	// A cluster that is more than one build shows is split by the run.
	case answer.Refused != "" && answer.Refused != "too-large":
		return fmt.Errorf("%w; nothing was started or changed", answer.Refusal())
	}
	for _, r := range answer.Repositories {
		if r.From != "" {
			a.say("builds made before are on %s of %s and not merged: this goes on from them", tool.Line(r.From, 80), tool.Quoted(r.Name))
		}
	}
	// forma's plan looks at each repository with the person's settings there.
	folders := []string{p.Folder}
	for _, r := range p.Repositories {
		if r.Path != "" {
			folders = append(folders, r.Path)
		}
	}
	env, err := environment(ctx, t.Home, stepEnv, folders...)
	if err != nil {
		return err
	}
	if err := c.Start(ctx, run.Request{
		Workflow: handoffWork,
		Work:     "handoff:" + p.ID + ":" + g.Node.ID,
		Input:    map[string]any{"project": p.ID, "node": g.Node.ID, "max_cost_usd": total, "env": env},
		Needs:    needHandoff,
		Hosts:    []string{"claude"},
		Limit:    "planning and the dry run call no model and cost nothing; nothing is built before you approve",
	}); err != nil {
		return err
	}
	// The run may have been left before its end, or have been turned down.
	after, err := t.Load(p.ID, g.Node.ID)
	if err != nil || after.Approval == before.Approval {
		return err
	}
	open, err := a.unbuilt(ctx, t, after)
	if err != nil {
		return err
	}
	return a.build(ctx, t, after, open, total)
}

// shellWord quotes a word of a command a person is told to run.
func shellWord(s string) string {
	s = tool.Line(s, 1000)
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./", r)
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// buildCommand is the forma command of one build.
func buildCommand(r handoff.Record, b handoff.Build) []string {
	return []string{"build", r.Project, "--node", b.Node, "--max-cost", strconv.FormatFloat(b.MaxUSD, 'f', 2, 64)}
}

// handoffAgain is the command that comes back to an approved plan.
func handoffAgain(r handoff.Record) string {
	return "lgts handoff " + shellWord(r.Name) + " " + shellWord(r.Project)
}

// lower holds the limits of the builds that are open to total in all.
func lower(builds []handoff.Build, open []int, total float64) error {
	sum := 0.0
	for _, i := range open {
		sum += builds[i].MaxUSD
	}
	if total <= 0 || total >= sum {
		return nil
	}
	for _, i := range open {
		builds[i].MaxUSD = math.Floor(total*builds[i].MaxUSD/sum*100) / 100
		if builds[i].MaxUSD < handoff.LeastUSD {
			return fmt.Errorf("%w: a limit of %.2f USD is too small for the %d builds left", errUsage, total, len(open))
		}
	}
	return nil
}

// left is the units of a build that forma would still build. The graph must be
// as it was when the plan was approved, and green.
func (a *app) left(ctx context.Context, t handoff.Tools, r handoff.Record, b handoff.Build) (int, error) {
	p, err := t.Find(ctx, r.Project)
	if err != nil {
		return 0, err
	}
	g, err := t.Green(ctx, p, r.Node)
	if err != nil {
		return 0, err
	}
	if !g.Green || g.Graph != r.Graph {
		return 0, fmt.Errorf("the graph changed since you approved the plan: nothing more is built. '%s' plans it again", handoffAgain(r))
	}
	answer, err := t.Plan(ctx, r.Project, b.Node)
	if err != nil {
		return 0, err
	}
	if err := answer.Refusal(); err != nil {
		return 0, err
	}
	n := 0
	for _, u := range answer.Units() {
		if slices.Contains(b.Units, u.Name) {
			n++
		}
	}
	return n, nil
}

// unbuilt is the builds of an approved plan, by their place in it, that have
// units forma would still build.
func (a *app) unbuilt(ctx context.Context, t handoff.Tools, r handoff.Record) ([]int, error) {
	var open []int
	for i, b := range r.Builds {
		n, err := a.left(ctx, t, r, b)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			open = append(open, i)
		}
	}
	return open, nil
}

// build runs forma build for each build of an approved plan, in this terminal,
// each only when the one before it ended well; or says which commands do. total
// is shared by the builds that are open.
func (a *app) build(ctx context.Context, t handoff.Tools, r handoff.Record, open []int, total float64) error {
	if err := lower(r.Builds, open, total); err != nil {
		return err
	}
	forma, release := a.interrupts(t.Forma)
	defer release()
	again := "'" + handoffAgain(r) + "' goes on with what is left"
	n := len(r.Builds)
	told := false
	for i, b := range r.Builds {
		left, err := a.left(ctx, t, r, b)
		if err != nil {
			return err
		}
		if left == 0 {
			if !told {
				a.say("build %d of %d is done already", i+1, n)
			}
			continue
		}
		command := buildCommand(r, b)
		if !onTerminal(a.stdout) {
			// What the later ones build depends on the earlier ones.
			if !told {
				fmt.Fprintln(a.stdout, "To build what you approved, run these in a terminal, in this order, each when the one before it ended well:")
				told = true
			}
			fmt.Fprintln(a.stdout, "  lgts forma "+strings.Join(command, " "))
			continue
		}
		a.say("build %d of %d: lgts forma %s", i+1, n, strings.Join(command, " "))
		code, err := forma(command)
		switch {
		case errors.Is(err, errStopped):
			return fmt.Errorf("%w before build %d of %d; %s", err, i+1, n, again)
		case err != nil:
			return err
		case code != 0:
			return fmt.Errorf("build %d of %d did not end well and no other was started; %s", i+1, n, again)
		}
		if left, err = a.left(ctx, t, r, b); err != nil {
			return err
		}
		if left > 0 {
			return fmt.Errorf("%s of build %d of %d not built (it was turned down, left or stopped, or some failed): no other build was started; %s",
				count(left, "unit"), i+1, n, again)
		}
	}
	if told {
		return nil
	}
	r.Done = true
	if err := t.Save(r); err != nil {
		return err
	}
	fmt.Fprintln(a.stdout, "All that was approved is built. Nothing is merged or pushed.")
	return nil
}
