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
	"github.com/locusipse/legatus/internal/config"
	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/route"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

type buildArgs struct {
	Node    *string
	Project *string
	MaxCost *string
	Stop    bool
}

// needBuild are the commands of the tools the work uses: an older one refuses
// them.
var needBuild = append(slices.Clip(needBuildForma), []run.Need{
	{Tool: "centurion", Args: []string{"delivery", "start", "--help"}, Says: "Usage: centurion delivery start "},
	needChange,
	// The pools of slots heavy commands wait in.
	{Tool: "centurion", Args: []string{"pool", "list", "--help"}, Says: "Usage: centurion pool list "},
	run.NeedsGrants,
	// A script of a repository as a command: one that knows no such entry
	// looks for a file of that name. Nothing can be at the path asked about, so
	// no eval runs.
	{Tool: "centurion", Args: []string{"eval", "--allow-program", "a/b:./c", "/dev/null/no"}, Says: "is not a directory or an eval file"},
}...)

// needBuildForma are needed to say which project is built, also to stop its
// build.
var needBuildForma = []run.Need{
	{Tool: "forma", Args: []string{"units", "-h"}},
	{Tool: "forma", Args: []string{"green", "-h"}},
	{Tool: "forma", Args: []string{"results", "-h"}},
	{Tool: "forma", Args: []string{"ask", "-h"}},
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

// rehearsalStep is the step that does a rehearsal. Its programs and workflows
// are those of the install this program is in: neither its input nor its
// environment names another.
func (a *app) rehearsalStep(ctx context.Context) error {
	self, dir, err := locate()
	if err != nil {
		return err
	}
	if h := filepath.Dir(filepath.Dir(self)); filepath.Base(self) == "lgs" && filepath.Base(filepath.Dir(self)) == "bin" {
		if _, err := manifest.Read(h); err == nil {
			dir = h
		}
	}
	centurion, err := route.Find(dir, self, "centurion")
	if err != nil {
		return &run.Error{Code: run.ExitNoTool, Message: err.Error()}
	}
	t := build.Tools{Self: self, Home: dir, Centurion: centurion}
	return t.RehearsalWorker(ctx, os.Stdin, a.stdout)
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
	ctx = a.tellPutBack(ctx)
	max := build.DefaultUSD
	if args.MaxCost == nil && !args.Stop {
		var err error
		if max, err = configured(config.BuildMaxCost, max); err != nil {
			return err
		}
	} else if args.MaxCost != nil {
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
	if err := c.Check(ctx, needBuildForma); err != nil {
		return err
	}
	t, err := buildTools()
	if err != nil {
		return err
	}
	p, node, err := named(ctx, t, args.Node, args.Project)
	if err != nil {
		// A change that was cut short may leave a design that forma cannot read.
		notes, failed := t.RecoverAll(ctx)
		for _, note := range notes {
			a.say("%s", note)
		}
		if len(notes) == 0 || failed != nil {
			return errors.Join(err, failed)
		}
		if p, node, err = named(ctx, t, args.Node, args.Project); err != nil {
			return err
		}
	}
	// The limit of what the models cost, as it is said before the run starts.
	limit := func(usd float64) string {
		return fmt.Sprintf("the models cost at most %.2f USD; planning and the rehearsal call none, and nothing is built before you approve", usd)
	}
	// One build of a project at a time.
	req := run.Request{
		Workflow: build.Workflow, Work: "build:" + p.ID, Needs: needBuild, Hosts: []string{"claude"}, Budget: buildBudget,
		Limit: limit(max),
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
	// A build that is open is joined or stopped whatever Centurion is
	// installed; a new one needs what needBuild says.
	if err := c.Check(ctx, needBuild); err != nil {
		return err
	}
	// What an earlier build changed is not said when this one is stopped.
	if err := t.ForgetMade(p.ID); err != nil {
		return err
	}
	// What an earlier build left when it was stopped with nobody looking.
	a.tidy(ctx, c, t, req, p.ID)
	switch note, err := t.Recover(ctx, p.ID); {
	case err != nil:
		return err
	case note != "":
		a.say("%s", note)
	}

	// Before what a half made change lacks is said: its advice may write over
	// what the person has edited since.
	if err := t.HalfMade(ctx, p); err != nil {
		return fmt.Errorf("%w; nothing was started", err)
	}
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
		return errors.New(build.Uncommitted(p.Folder))
	}
	asked, err := t.Asked(ctx, answer)
	if err != nil {
		return err
	}
	// An answer whose change is not made comes first: what is built follows it.
	questions, err := t.Answered(ctx, answer)
	if err != nil {
		return err
	}
	drafts := answer.Unfollowed(node, questions)
	for _, line := range append(build.Undecided(questions, p.Folder), build.TooLong(questions, p.Folder)...) {
		a.say("%s", line)
	}
	if node != "" {
		if line := answer.Elsewhere(questions); line != "" {
			a.say("%s", line)
		}
	}
	if drafts > 0 {
		limit = func(usd float64) string {
			return fmt.Sprintf("the models cost at most %.2f USD in all; %s; planning and the rehearsal call none, and nothing is built before you approve",
				usd, build.DraftCost(drafts, usd))
		}
		req.Limit = limit(max)
	}
	var recorded, prior *review
	var did []build.Did
	done, all := answer.Current()
	unmerged, err := answer.Unmerged(ctx)
	if err != nil {
		return err
	}
	switch {
	case drafts > 0 && len(unmerged) == 0:
	case len(answer.Units) == 0 && len(unmerged) == 0:
		a.say("there is nothing to build: %s", build.NoParts(p.Name, p.Folder))
		return nil
	case all && drafts == 0:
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
		// The review that counts is the latest of this work.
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
			a.say("the review %s%s: the branch is not reviewed for this one", prior.itsDesign(), dropped(prior.Units, answer))
			break
		}
		if did, err = didBefore(ctx, c, answer); err != nil {
			return err
		}
		owed, err := answer.Owes(ctx, &prior.Recorded, unmerged, did, asked)
		if err != nil {
			return err
		}
		// What a review found and did not keep is found again by another, and by
		// nothing else: without it the branch is never called ready.
		if prior.Cut > 0 && !owed.Blocks() {
			a.say("the last review found more than is kept: the branch is reviewed again")
			break
		}
		// Something is left to do: fixing, checking the evals again, asking what
		// was not asked, saying the verdict without what was turned down, or what
		// requires a patched unit.
		if owed.Patchable() || prior.EvalsOpen || owed.Changes(prior.Recorded) {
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
	// What could never run is said before a profile is drafted, which is paid.
	own := []string{t.Self, filepath.Join(t.Home, "bin", "lgs")}
	if _, err := programs(answer, own...); err != nil {
		return fmt.Errorf("%w; nothing was started or changed", err)
	}
	// Before the one question of the build: the profiles its commands are run by.
	found, ready, spent, settle, err := a.profiled(ctx, c, p.ID, answer, func() (build.Answer, error) { return t.Units(ctx, p.ID, node, nil) }, env, max)
	if err != nil || !ready {
		return err
	}
	if spent > 0 {
		left := cents(math.Max(max-spent, 0))
		switch kind, why, _, err := answer.Ready(ctx, left); {
		case err != nil:
			return err
		case kind != "":
			return fmt.Errorf("drafting the profile cost %.2f USD of the limit of %.2f, and of the %.2f left: %s", spent, max, left,
				strings.TrimSuffix(why, ", and nothing was started"))
		}
		req.Limit = fmt.Sprintf("%s. Drafting the profile cost %.2f USD of the limit of %.2f", limit(left), spent, max)
		max = left
	}
	for name, value := range toolCaches(ctx) {
		env[name] = value
	}
	if did == nil {
		if did, err = didBefore(ctx, c, answer); err != nil {
			return err
		}
	}
	input := map[string]any{"project": p.ID, "node": node, "max_cost_usd": max, "env": env, "did": did, "drafts": drafts > 0}
	// As a text, which the workflows pass on as it is: an empty list stays one.
	if len(found) > 0 {
		data, err := json.Marshal(found)
		if err != nil {
			return err
		}
		input["profiles"] = string(data)
	}
	if prior != nil {
		prior.Lines = nil
		input["prior"] = prior
	}
	if recorded != nil {
		recorded.Lines = nil // the run says its own
		input["recorded"] = recorded
	}
	req.Input = input
	// What the commands name: the run is granted these, and runs no other.
	input["path"] = os.Getenv("PATH")
	if input["programs"], err = programs(answer, own...); err != nil {
		return fmt.Errorf("%w; nothing was started or changed", err)
	}
	if named := input["programs"].([]string); len(named) > 0 {
		a.say("%s", allowing(p.Name, named))
	}
	// What a draft that was left cost is in this build's limit: it is paid.
	if err := settle(); err != nil {
		return err
	}
	err = c.Start(ctx, req)
	a.tidy(ctx, c, t, req, p.ID)
	return err
}

// allowing says, before Centurion may ask, why a build of the project wants to
// run the programs and what allowing them means.
func allowing(project string, programs []string) string {
	return fmt.Sprintf("the evals of %s run commands on this machine. If Centurion now asks to allow one of these, that is why: %s. "+
		"What you allow holds for lgs's build on this machine: a program such as make for every project, a script of a repository for this project only. "+
		"To take one back: 'lgs centurion grant list', then 'lgs centurion grant remove <label>'.",
		tool.Quoted(project), tool.Line(strings.Join(programs, ", "), 400))
}

// programs are what the commands of a build's evals name, as the run is
// granted them; the run adds its own lgs, which is one of own and which no
// command may run. A bare name is the program PATH finds, by its full path, and a
// script of a repository is the entry that names it.
func programs(answer build.Answer, own ...string) ([]string, error) {
	out := []string{}
	for repository, commands := range answer.Commands(true) {
		for _, argv := range commands {
			if build.RunsLgs(argv[0], os.Getenv("PATH"), own...) {
				return nil, errors.New(build.OwnLgs(argv[0]))
			}
			name, err := build.ProgramName(answer.Project.ID, repository, argv[0])
			if err != nil {
				return nil, err
			}
			if !strings.Contains(argv[0], "/") || filepath.IsAbs(argv[0]) {
				if name, err = exec.LookPath(argv[0]); err != nil {
					return nil, fmt.Errorf("a command of an eval needs %s, which is not found: %w", argv[0], err)
				}
				// Centurion grants neither to a command.
				to, err := filepath.EvalSymlinks(name)
				if err != nil {
					return nil, fmt.Errorf("find %s: %w", name, err)
				}
				vendor := func(path string) bool { return slices.Contains([]string{"claude", "codex"}, filepath.Base(path)) }
				if vendor(name) || vendor(to) {
					return nil, fmt.Errorf("a command of an eval starts %s, and Centurion lets no command start claude or codex", argv[0])
				}
			}
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return out, nil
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
		a.say("%s; nothing was changed. The review of the build that is in your checkout %s%s: what is "+
			"checked out is not reviewed for this one. To have it reviewed, check out the commit its branch started from, then "+
			"run lgs build again", built, reviewed.itsDesign(), dropped(reviewed.Units, answer))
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

// otherDesign reports whether the review is not known to be of this design.
func (r review) otherDesign(graph string) bool { return r.Graph != graph }

// itsDesign says why a review of another design is one.
func (r review) itsDesign() string {
	if r.Graph == "" {
		return "does not say which design it was of"
	}
	return "was of an earlier design"
}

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

// latestReview is the latest completed review of the work on the branches, also
// when history was rewritten since.
func latestReview(ctx context.Context, c *run.Client, project string, answer build.Answer, unmerged []build.Span) (*review, error) {
	return reviewOf(ctx, c, project, func(r review) (bool, error) { return answer.Of(ctx, r.Tips, unmerged) })
}

// didBefore is what completed runs of the unit workflow say they did to units,
// also those of a build that did not end: every answer of whether a commit
// changed what its unit gives, and the latest check of each unit that requires
// another. Which project a commit is of, its name says.
func didBefore(ctx context.Context, c *run.Client, answer build.Answer) ([]build.Did, error) {
	requires, checked := map[string]string{}, map[string]bool{}
	for _, u := range answer.Units {
		if len(u.Waits) > 0 {
			requires[u.Unit] = u.Repository
		}
	}
	out := []build.Did{}
	err := c.Completed(ctx, build.UnitWorkflow, func(result json.RawMessage) bool {
		var r struct {
			Units []build.Did `json:"units"`
		}
		if json.Unmarshal(result, &r) != nil {
			return false
		}
		// The units of a run are in the order it did them.
		for _, d := range slices.Backward(r.Units) {
			latest := d.Checked() && !checked[d.Unit] && requires[d.Unit] != "" && answer.There(ctx, requires[d.Unit], d.On)
			if latest {
				checked[d.Unit] = true
			} else {
				d.On = nil
			}
			if latest || d.Changed != nil && d.Commit != "" {
				out = append(out, d)
			}
		}
		return false
	})
	return out, err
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
		a.sayMade(ctx, t, p, false)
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
	a.sayMade(ctx, t, p, true)
	if on, err := c.Active(ctx, req); err != nil || on != "" {
		a.say("the build has not ended yet: it may still be running a command. Its worktrees stay; 'lgs build --stop' again removes them once it has ended")
		return nil
	}
	a.tidy(ctx, c, t, req, p.ID)
	a.say("what it committed stays on its branch; lgs build goes on from it")
	return nil
}

// sayMade waits for a change of the design that is being made and names those
// that the build made: the person approved them, and a stop does not undo them.
// With no build under way, it says them only when it had one to wait for.
func (a *app) sayMade(ctx context.Context, t build.Tools, p links.Project, underWay bool) {
	commits, waited, on, err := t.Made(ctx, p, time.Minute, func() {
		a.say("a change of the design is still being made: waiting for it")
	})
	for _, commit := range commits {
		if underWay || waited {
			a.say("the change of the design that you approved, which follows your answers, is made and stays: commit %s in %s", commit, p.Folder)
		}
	}
	switch {
	case on:
		a.say("a change of the design is still being made in %s: it is not stopped", p.Folder)
	case err != nil:
		a.say("whether a change of the design was made cannot be read: %v", err)
	}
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
