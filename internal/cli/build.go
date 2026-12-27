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
	if done, all := answer.Current(); all {
		unmerged, err := answer.Unmerged(ctx)
		if err != nil {
			return err
		}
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
		// said again, and one that is missing is all that the run does.
		tips := build.Tips(unmerged)
		reviewed, err := reviewOf(ctx, c, p.ID, func(read map[string]string) (bool, error) {
			for repository, tip := range tips {
				if read[repository] != tip {
					return false, nil
				}
			}
			return true, nil
		})
		if err != nil {
			return err
		}
		if reviewed != nil {
			a.say("there is nothing to build: %d units are built and current, and their branch was reviewed; nothing was changed and no model was called", done)
			for _, line := range reviewed {
				fmt.Fprintln(a.stdout, line)
			}
			return nil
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
	req.Input = map[string]any{"project": p.ID, "node": node, "max_cost_usd": max, "env": env}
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
	reviewed, err := reviewOf(ctx, c, project, func(read map[string]string) (bool, error) { return answer.Covers(ctx, read) })
	if err != nil {
		return err
	}
	if reviewed == nil {
		a.say("%s; nothing was changed. No review of what is checked out is recorded: lgs build reviews what a build's branch holds "+
			"and the checkout does not. To have it reviewed, check out the commit its branch started from, then run lgs build again", built)
		return nil
	}
	a.say("%s; nothing was changed and no model was called. The review of the build that is in your checkout said:", built)
	for _, line := range reviewed {
		fmt.Fprintln(a.stdout, line)
	}
	return nil
}

// reviewOf is what the latest completed review of the project said whose tips
// match, or nil when there is none.
func reviewOf(ctx context.Context, c *run.Client, project string, match func(tips map[string]string) (bool, error)) (lines []string, err error) {
	var failed error
	err = c.Completed(ctx, build.ReviewWorkflow, func(result json.RawMessage) bool {
		var r struct {
			Project  string            `json:"project"`
			Reviewed bool              `json:"reviewed"`
			Tips     map[string]string `json:"tips"`
			Lines    []string          `json:"lines"`
		}
		if json.Unmarshal(result, &r) != nil || r.Project != project || !r.Reviewed {
			return false
		}
		ok, err := match(r.Tips)
		if ok {
			lines = append([]string{}, r.Lines...)
		}
		failed = err
		return ok || err != nil
	})
	return lines, errors.Join(err, failed)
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
