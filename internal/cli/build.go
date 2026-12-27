package cli

// `lgs build` builds the units of a project's design that are not built, and has
// the branch reviewed. It is one run, which plans, rehearses, asks the person
// once, builds and reviews; here it is found, started or joined, and what an
// ended build left is tidied.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/build"
	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/route"
	"github.com/locusipse/legatus/internal/run"
)

type buildArgs struct {
	Node    *string
	Project *string
	MaxCost *string
	Stop    bool
}

// needBuild are the commands of the tools the work uses: an older one refuses
// them.
var needBuild = []run.Need{
	{Tool: "forma", Args: []string{"units", "-h"}},
	{Tool: "forma", Args: []string{"green", "-h"}},
	{Tool: "forma", Args: []string{"results", "-h"}},
	{Tool: "centurion", Args: []string{"delivery", "start", "--help"}},
}

// buildBudget is what a build's run keeps more of than other work: every turn
// of every unit is in it. An activity that was cut off, as by the daemon dying,
// keeps its share for good, and a share is the whole divided by the activities
// at a time: with more of those, a build outlives more such deaths.
var buildBudget = map[string]int64{
	"input_bytes": 256 << 20, "result_bytes": 256 << 20, "evidence_bytes": 256 << 20, "activity_concurrency": 16,
	// Of the whole run and its child runs: a unit takes some twenty activities,
	// and more when it is tried again. This is the most Centurion allows.
	"attempt_ceiling": 65536,
}

// buildTools finds the programs the work asks.
func buildTools() (build.Tools, error) {
	self, dir, err := locate()
	if err != nil {
		return build.Tools{}, err
	}
	t := build.Tools{Self: self, Home: dir}
	for name, into := range map[string]*string{"forma": &t.Forma, "centurion": &t.Centurion} {
		if *into, err = route.Find(dir, self, name); err != nil {
			return t, &run.Error{Code: run.ExitNoTool, Message: err.Error()}
		}
	}
	return t, nil
}

func (a *app) buildStep(ctx context.Context, name string) error {
	t, err := buildTools()
	if err != nil {
		return err
	}
	return t.Step(ctx, name, os.Stdin, a.stdout)
}

// named says which project and node the arguments of `lgs build` name. One
// argument alone is a project when forma knows a project by it, and else a
// node of the project of the current directory.
func named(ctx context.Context, t build.Tools, node, project *string) (links.Project, string, error) {
	given := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	n, ref := given(node), given(project)
	if n != "" && ref == "" {
		if p, err := t.Find(ctx, n); err == nil {
			return p, "", nil
		}
	}
	p, err := t.Find(ctx, ref)
	return p, n, err
}

func (a *app) build(ctx context.Context, args *buildArgs) error {
	max := build.DefaultUSD
	if args.MaxCost != nil {
		v, err := usd(*args.MaxCost, math.Inf(1))
		if err != nil {
			return err
		}
		if v > build.MostUSD {
			return fmt.Errorf("%w: --max-cost takes at most %.0f US dollars for a build", errUsage, build.MostUSD)
		}
		max = v
	}
	c, err := a.work()
	if err != nil {
		return err
	}
	if err := c.Check(ctx, needBuild); err != nil {
		return err
	}
	t, err := buildTools()
	if err != nil {
		return err
	}
	p, node, err := named(ctx, t, args.Node, args.Project)
	if err != nil {
		return err
	}
	// One build of a project at a time.
	req := run.Request{
		Workflow: build.Workflow, Work: "build:" + p.ID, Needs: needBuild, Hosts: []string{"claude"}, Budget: buildBudget,
		Limit: fmt.Sprintf("the models cost at most %.2f USD; planning and the rehearsal call none, and nothing is built before you approve", max),
	}
	if args.Stop {
		return a.stopBuild(ctx, c, t, req, p)
	}
	if args.Node != nil || args.MaxCost != nil {
		req.Kept = "it keeps the node and the options it was started with; to start over: 'lgs build --stop', then 'lgs build' again"
	}
	if joined, err := c.Join(ctx, req); joined || err != nil {
		a.tidy(ctx, c, t, req, p.ID)
		return err
	}
	// What an earlier build left when it was stopped with nobody looking.
	a.tidy(ctx, c, t, req, p.ID)

	g, err := t.Green(ctx, p.Folder, node)
	if err != nil {
		return err
	}
	if !g.Green {
		return fmt.Errorf("%s", g.NotGreen(node, p.Name))
	}
	// With nothing to build there is no run.
	answer, err := t.Units(ctx, p.ID, node, nil)
	switch {
	case err != nil:
		return err
	case answer.Refused != "":
		return fmt.Errorf("%s; nothing was started or changed", answer.Why)
	case !answer.Committed:
		return fmt.Errorf("the design has changes that are not committed: commit or restore them in %s, then run lgs build again", p.Folder)
	}
	var recorded, prior *review
	var settled, gave []string
	done, all := answer.Current()
	unmerged, err := answer.Unmerged(ctx)
	if err != nil {
		return err
	}
	switch {
	case all:
		if len(unmerged) == 0 {
			return a.checkedOut(ctx, c, p.ID, answer, done)
		}
		switch holds, err := answer.Holds(ctx, unmerged); {
		case err != nil:
			return err
		case !holds:
			a.say("there is nothing to build: %d units are built and current; nothing was changed. %s", done, build.NoUnit(unmerged))
			return nil
		}
		// What a build's branch holds is reviewed once: a review that was done is
		// said again, unless something is left to do about it, and one that is
		// missing is what the run does.
		// The review that counts is the latest of this work: of the commits that
		// are there now when it is of this design.
		prior, err = latestReview(ctx, c, p.ID, answer, unmerged)
		if err != nil {
			return err
		}
		if prior == nil {
			break
		}
		read, err := prior.read(ctx, answer, unmerged)
		if err != nil {
			return err
		}
		if !read {
			break
		}
		// A review of an earlier design is not one of this design.
		if prior.otherDesign(answer.Graph) {
			a.say("the review was of an earlier design%s: the branch is not reviewed for this one", dropped(prior.Units, answer))
			break
		}
		if settled, gave, err = followedBy(ctx, c, p.ID); err != nil {
			return err
		}
		owed, err := answer.Owes(ctx, &prior.Recorded, unmerged, settled, gave)
		if err != nil {
			return err
		}
		// Something is left to do: fixing, checking the evals again, or what
		// requires a patched unit.
		if prior.Fixable() || prior.EvalsOpen || len(owed.Patches) > 0 {
			recorded = prior
			break
		}
		a.say("there is nothing to build: %d units are built and current, and their branch was reviewed; nothing was changed and no model was called", done)
		for _, line := range prior.Lines {
			fmt.Fprintln(a.stdout, line)
		}
		return nil
	case len(unmerged) > 0:
		// What an earlier review left open goes into the next one.
		if prior, err = latestReview(ctx, c, p.ID, answer, unmerged); err != nil {
			return err
		}
	}
	// What the plan would refuse is refused before a run is started.
	switch kind, why, _, err := answer.Ready(ctx, max); {
	case err != nil:
		return err
	case kind != "":
		return fmt.Errorf("%s; nothing was started or changed", strings.TrimSuffix(why, ", and nothing was started"))
	}
	// The plan looks at each repository with the person's settings there.
	folders := []string{p.Folder}
	for _, r := range answer.Repositories {
		if r.Path != "" && r.Problem == "" {
			folders = append(folders, r.Path)
		}
	}
	env, err := environment(ctx, t.Home, nil, folders...)
	if err != nil {
		return err
	}
	for name, value := range toolCaches(ctx) {
		env[name] = value
	}
	if settled == nil {
		if settled, gave, err = followedBy(ctx, c, p.ID); err != nil {
			return err
		}
	}
	input := map[string]any{"project": p.ID, "node": node, "max_cost_usd": max, "env": env, "settled": settled, "gave": gave}
	if prior != nil {
		prior.Lines = nil
		input["prior"] = prior
	}
	if recorded != nil {
		recorded.Lines = nil // the run says its own
		input["recorded"] = recorded
	}
	req.Input = input
	err = c.Start(ctx, req)
	a.tidy(ctx, c, t, req, p.ID)
	return err
}

// checkedOut says what there is to say when what is checked out, or was merged,
// holds all that was built: no review reads anything of it, so a recorded one
// is said again, and else how to get one.
func (a *app) checkedOut(ctx context.Context, c *run.Client, project string, answer build.Answer, done int) error {
	built := fmt.Sprintf("there is nothing to build: %d units are built and current", done)
	// With no branch of a build there is nothing that says a review was missed.
	if !slices.ContainsFunc(answer.Repositories, func(r build.Repository) bool { return r.Last > 0 }) {
		a.say("%s; nothing was changed", built)
		return nil
	}
	reviewed, err := reviewOf(ctx, c, project, func(r review) (bool, error) { return answer.Covers(ctx, r.Tips) })
	if err != nil {
		return err
	}
	if reviewed == nil {
		a.say("%s; nothing was changed. No review of what is checked out is recorded: lgs build reviews what a build's branch holds "+
			"and the checkout does not. To have it reviewed, check out the commit its branch started from, then run lgs build again", built)
		return nil
	}
	if reviewed.otherDesign(answer.Graph) {
		a.say("%s; nothing was changed. The review of the build that is in your checkout was of an earlier design%s: what is "+
			"checked out is not reviewed for this one. To have it reviewed, check out the commit its branch started from, then "+
			"run lgs build again", built, dropped(reviewed.Units, answer))
		return nil
	}
	a.say("%s; nothing was changed and no model was called. The review of the build that is in your checkout said:", built)
	for _, line := range reviewed.Lines {
		fmt.Fprintln(a.stdout, line)
	}
	return nil
}

// A review is what Centurion keeps of a completed one.
type review struct {
	build.Recorded
	Project  string   `json:"project"`
	Reviewed bool     `json:"reviewed"`
	Lines    []string `json:"lines,omitempty"`
	// What it read, and what a verdict that is said again is made of.
	Scope    []build.Span      `json:"scope,omitempty"`
	Read     []json.RawMessage `json:"read"`
	Unopened []json.RawMessage `json:"unopened"`
	Units    []string          `json:"units"`
	Fix      json.RawMessage   `json:"fix"`
}

// otherDesign reports whether the review is known to be of another design.
func (r review) otherDesign(graph string) bool { return r.Graph != "" && r.Graph != graph }

// read says whether a review read all that unmerged holds: the same tips, from
// no later than where each difference now begins. One of a part does not count
// for the whole.
func (r review) read(ctx context.Context, answer build.Answer, unmerged []build.Span) (bool, error) {
	for _, s := range unmerged {
		if r.Tips[s.Repository] != s.Tip {
			return false, nil
		}
		// A review that did not keep where it began is taken by its tips.
		if len(r.Scope) == 0 {
			continue
		}
		i := slices.IndexFunc(r.Scope, func(o build.Span) bool { return o.Repository == s.Repository })
		if i < 0 {
			return false, nil
		}
		if ok, err := answer.Begins(ctx, r.Scope[i], s); err != nil || !ok {
			return false, err
		}
	}
	return len(r.Tips) == len(unmerged), nil
}

// dropped names the units a review read that the design no longer has.
func dropped(reviewed []string, answer build.Answer) string {
	gone := slices.DeleteFunc(slices.Clone(reviewed), func(name string) bool {
		return slices.ContainsFunc(answer.Units, func(u *build.Unit) bool { return u.Unit == name })
	})
	if len(gone) == 0 {
		return ""
	}
	return ", and the design no longer has " + strings.Join(gone, ", ") + ", which the branch still holds"
}

// reviewOf is the latest completed review of the project that matches, or nil
// when there is none.
func reviewOf(ctx context.Context, c *run.Client, project string, match func(review) (bool, error)) (out *review, err error) {
	var failed error
	err = c.Completed(ctx, build.ReviewWorkflow, func(result json.RawMessage) bool {
		var r review
		if json.Unmarshal(result, &r) != nil || r.Project != project || !r.Reviewed {
			return false
		}
		ok, err := match(r)
		if ok {
			out = &r
		}
		failed = err
		return ok || err != nil
	})
	return out, errors.Join(err, failed)
}

// latestReview is the latest completed review of the work on the branches: one
// whose commits are in their history, else one whose commits were rewritten.
func latestReview(ctx context.Context, c *run.Client, project string, answer build.Answer, unmerged []build.Span) (*review, error) {
	var rewritten *review
	within, err := reviewOf(ctx, c, project, func(r review) (bool, error) {
		of, in, err := answer.Line(ctx, r.Tips, unmerged)
		if err != nil || !of {
			return false, err
		}
		if !in && rewritten == nil {
			rewritten = &r
		}
		return in, nil
	})
	if within == nil {
		within = rewritten
	}
	return within, err
}

// followedBy says what recorded runs hold of patches: the commits that
// completed builds say they followed up, and those that the check of a unit,
// also of a build that did not end, found to have changed what the unit gives.
func followedBy(ctx context.Context, c *run.Client, project string) (settled, gave []string, err error) {
	settled, gave = []string{}, []string{}
	err = c.Completed(ctx, build.Workflow, func(result json.RawMessage) bool {
		// A build's result is inside what its run ended with.
		var r struct {
			Result struct {
				Project string   `json:"project"`
				Settled []string `json:"settled"`
			} `json:"result"`
		}
		if json.Unmarshal(result, &r) == nil && r.Result.Project == project {
			settled = append(settled, r.Result.Settled...)
		}
		return false
	})
	if err != nil {
		return nil, nil, err
	}
	// A commit's name says the project: no other has it.
	err = c.Completed(ctx, build.UnitWorkflow, func(result json.RawMessage) bool {
		var r struct {
			Units []struct {
				Changed bool   `json:"changed"`
				Commit  string `json:"commit"`
			} `json:"units"`
		}
		if json.Unmarshal(result, &r) == nil {
			for _, u := range r.Units {
				if u.Changed && u.Commit != "" {
					gave = append(gave, u.Commit)
				}
			}
		}
		return false
	})
	return settled, gave, err
}

// tidy records what the commits of an ended build hold and removes its
// worktrees, when it left any. While a build of the project is under way, its
// worktrees are its own.
func (a *app) tidy(ctx context.Context, c *run.Client, t build.Tools, req run.Request, project string) {
	if !t.Left(project) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	id, err := c.Active(ctx, req)
	if err == nil && id == "" {
		err = t.Tidy(ctx, project)
	}
	if err != nil {
		a.say("tidying up after the last build: %v", err)
	}
}

func (a *app) stopBuild(ctx context.Context, c *run.Client, t build.Tools, req run.Request, p links.Project) error {
	id, err := c.Active(ctx, req)
	if err != nil {
		return err
	}
	if id == "" {
		a.say("no build of %s is under way", p.Name)
		a.tidy(ctx, c, t, req, p.ID)
		return nil
	}
	if err := c.Cancel(ctx, id); err != nil {
		return err
	}
	// A run that is cancelled is live until what it runs has ended.
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if on, err := c.Active(ctx, req); err == nil && on == "" {
			break
		}
	}
	if on, err := c.Active(ctx, req); err != nil || on != "" {
		a.say("the build has not ended yet: it may still be running a command. Its worktrees stay; 'lgs build --stop' again removes them once it has ended")
		return nil
	}
	a.tidy(ctx, c, t, req, p.ID)
	a.say("what it committed stays on its branch; lgs build goes on from it")
	return nil
}

// toolCaches are the folders of compilers and their downloads, which an eval's
// command would otherwise look for in the run's empty home.
func toolCaches(ctx context.Context) map[string]string {
	out := map[string]string{}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "env", "-json", "GOCACHE", "GOMODCACHE")
	// In no module, and with nothing downloaded to answer.
	cmd.Dir, cmd.Env = os.TempDir(), append(os.Environ(), "GOTOOLCHAIN=local")
	var said map[string]string
	if b, err := cmd.Output(); err == nil && json.Unmarshal(b, &said) == nil {
		for name, path := range said {
			if filepath.IsAbs(path) || path == "off" {
				out[name] = path
			}
		}
	}
	rustup := os.Getenv("RUSTUP_HOME")
	if home, err := os.UserHomeDir(); rustup == "" && err == nil {
		rustup = filepath.Join(home, ".rustup")
	}
	if info, err := os.Stat(strings.TrimSpace(rustup)); filepath.IsAbs(rustup) && err == nil && info.IsDir() {
		out["RUSTUP_HOME"] = rustup
	}
	return out
}
