package build

// The steps of the workflows legatus/build and legatus/build-unit, as `lgs
// step` runs them: the branch and worktrees, what a turn of the builder or the
// judge is given, what the builder writes, the evals that name a command and
// the commit of a unit that passed. A step that runs commands holds a lock of
// the project while it does, which stopping a build waits for. A step run
// again, also after it was killed, gives the same end. A step's refusal is one
// of uncommitted, node, plan, repositories, dirty, graph-changed, branch,
// worktree, work, too-large, conflict, undoes, merged, waits or failed.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/locusipse/legatus/internal/atomicfile"
)

// The folder of the Legatus home that holds the worktrees of builds, and the
// locks. It is under work/, which uninstalling removes.
const buildsDir = "work/builds"

// commandLimit is the most one command of an eval may take, where the
// repository's profile does not say.
const commandLimit = 5 * time.Minute

// A stepRefusal is why a step did nothing.
type stepRefusal struct {
	Refused string `json:"refused"`
	Why     string `json:"why"`
}

// errChanged is that the design is not the one the step loaded: the step
// refuses graph-changed.
var errChanged = errors.New("the design changed since the build was planned")

// A step is one step on one project.
type step struct {
	t   Tools
	ctx context.Context
	in  stepInput
	u   Answer
	all []*Unit
	// built is what is built by the commits it was asked of, by those.
	built map[string]map[string]Built
}

// load asks forma for the project's units; spec names the unit whose spec is
// wanted. A refusal of forma's is the step's.
func (x *step) load(node, spec string) (*stepRefusal, error) {
	var specs []string
	if spec != "" {
		specs = []string{spec}
	}
	a, err := x.t.Units(x.ctx, x.in.Project, node, nil, specs...)
	if err != nil {
		return nil, err
	}
	if a.Refused != "" {
		return &stepRefusal{a.Refused, a.Why}, nil
	}
	x.u, x.all, x.built = a, a.Units, map[string]map[string]Built{}
	return nil, nil
}

func (x *step) find(name string) *Unit {
	for _, u := range x.all {
		if u.Unit == name {
			return u
		}
	}
	return &Unit{Unit: name}
}

// repo is a repository of the project on this machine.
func (x *step) repo(name string) (Repo, *stepRefusal) {
	repositories := map[string]Repository{}
	for _, r := range x.u.Repositories {
		repositories[r.Name] = r
	}
	if no := unusable(repositories, name); no != "" {
		return Repo{}, &stepRefusal{"repositories", no}
	}
	return Repo{Dir: repositories[name].Path}, nil
}

// tip is where the build stands in a repository: its branch, and before there
// is one, the commit it would start from. It is "" for one that is not here.
func (x *step) tip(name string) (string, error) {
	repo, refused := x.repo(name)
	if refused != nil {
		return "", nil
	}
	if x.in.Branch != "" {
		if tip, err := repo.Tip(x.in.Branch); err != nil || tip != "" {
			return tip, err
		}
	}
	for _, r := range x.u.Repositories {
		if r.Name == name {
			return r.Base, nil
		}
	}
	return "", nil
}

// records is what is built, by unit ID, on the build's tip of each repository;
// in the repository name, at commit when that is given.
func (x *step) records(name, commit string) (map[string]Built, error) {
	at := map[string]string{}
	for _, r := range x.u.Repositories {
		// Of a repository with no unit nothing is asked: one that cannot be read
		// must not fail the others.
		if !slices.ContainsFunc(x.all, func(u *Unit) bool { return u.Repository == r.Name }) {
			continue
		}
		tip, err := x.tip(r.Name)
		if err != nil {
			return nil, err
		}
		if r.Name == name && commit != "" {
			tip = commit
		}
		if tip != "" {
			at[r.Name] = tip
		}
	}
	asked, err := json.Marshal(at)
	if err != nil {
		return nil, err
	}
	if records, ok := x.built[string(asked)]; ok {
		return records, nil
	}
	a, err := x.t.Units(x.ctx, x.in.Project, "", at)
	switch {
	case err != nil:
		return nil, err
	case a.Refused != "":
		return nil, errors.New(a.Why)
	case a.Graph != x.u.Graph:
		return nil, errChanged
	}
	records := map[string]Built{}
	for _, u := range a.Units {
		records[u.ID] = u.Built
	}
	x.built[string(asked)] = records
	return records, nil
}

// folder holds the worktrees of the build, or of all the project's builds when
// no branch is named, outside every repository.
func (x *step) folder() (string, error) {
	home, err := filepath.EvalSymlinks(x.t.Home)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, buildsDir, x.u.Project.ID, strings.ReplaceAll(x.in.Branch, "/", "-")), nil
}

// held reports whether a unit is built, on the branch where there is one. One
// whose repository is not here is not.
func (x *step) held(u *Unit) (bool, error) {
	if _, refused := x.repo(u.Repository); refused != nil {
		return false, nil
	}
	records, err := x.records("", "")
	return records[u.ID].Holds(), err
}

// evals is the evals a build of u runs or skips as things stand: its own, where
// an accept line that needs a unit that is not built is a skip that names it,
// and the accept lines of other units that all they need is built for.
func (x *step) evals(u *Unit) ([]Eval, error) {
	held := map[string]bool{}
	missing := func(e Eval) (string, error) {
		for _, name := range e.Needs {
			is, known := held[name]
			if !known {
				var err error
				if is, err = x.held(x.find(name)); err != nil {
					return "", err
				}
				held[name] = is
			}
			if !is {
				return name, nil
			}
		}
		return "", nil
	}
	out := []Eval{}
	for _, e := range u.Evals {
		name, err := missing(e)
		if err != nil {
			return nil, err
		}
		if name != "" {
			e.Method, e.Commands, e.Why = NotRun, nil, "it needs "+name+", which is not built"
		}
		out = append(out, e)
	}
	for _, e := range u.Shared {
		if name, err := missing(e); err != nil {
			return nil, err
		} else if name == "" {
			out = append(out, e)
		}
	}
	return out, nil
}

// prepare makes the branch, when there is none, and gives a worktree at its
// tip.
func (x *step) prepare(u *Unit, repo Repo) (any, error) {
	unlock, err := x.lock(x.ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if tip, err := repo.Tip(x.in.Branch); err != nil {
		return nil, err
	} else if tip == "" {
		// Before the first write in the repository.
		if changed, err := repo.Changed(); err != nil {
			return nil, err
		} else if changed > 0 {
			return stepRefusal{"dirty", repo.Dir + " has changes that are not committed"}, nil
		}
	}
	// A unit that is built is worked on where the build stands. Its branch is
	// made with the commit, so that a patch that makes none leaves none.
	var tip string
	if x.in.Was == "" {
		tip, err = repo.Branch(x.in.Branch, x.in.Base)
	} else if tip, err = repo.Tip(x.in.Branch); err == nil && tip == "" {
		tip = x.in.Base
	} else if err == nil {
		// Refused when a person has it checked out, before a turn is paid for.
		tip, err = repo.Branch(x.in.Branch, x.in.Base)
	}
	if err != nil {
		return stepRefusal{"branch", err.Error()}, nil
	}
	dir, err := x.worktree(u)
	if err != nil {
		return nil, err
	}
	// No unit's worktree is named like the marker: theirs start with "unit-".
	ready := filepath.Join(filepath.Dir(dir), "ready-"+u.Unit)
	// What is committed from here on is not recorded yet.
	os.Remove(filepath.Join(filepath.Dir(dir), recordedMark))
	// One that is whole is kept: it may hold the builder's work.
	at, readErr := os.ReadFile(ready)
	if _, err := repo.Linked(dir); err == nil && readErr == nil && !x.in.Fresh {
		tip = string(at)
	} else {
		os.Remove(ready)
		if err := repo.AddWorktree(dir, tip); err != nil {
			return nil, err
		}
		if err := atomicfile.Write(ready, []byte(tip), 0o600); err != nil {
			return nil, err
		}
	}
	// The commits the unit's evals are run on: its own repository's, and what the
	// others hold now.
	on := map[string]string{u.Repository: tip}
	for _, r := range x.u.Repositories {
		if r.Name != u.Repository {
			other, err := x.tip(r.Name)
			if err != nil {
				return nil, err
			}
			if other != "" {
				on[r.Name] = other
			}
		}
	}
	return map[string]any{"unit": u.Unit, "repository": u.Repository, "path": u.Path, "branch": x.in.Branch,
		"tip": tip, "worktree": dir, "at": on}, nil
}

// worktree is where the builder of a unit works.
func (x *step) worktree(u *Unit) (string, error) {
	folder, err := x.folder()
	return filepath.Join(folder, "unit-"+u.Unit), err
}

// opened is the builder's worktree, which prepare made.
func (x *step) opened(u *Unit, repo Repo) (Worktree, *stepRefusal) {
	dir, err := x.worktree(u)
	if err == nil {
		var w Worktree
		if w, err = repo.Linked(dir); err == nil {
			return w, nil
		}
	}
	return Worktree{}, &stepRefusal{"worktree", err.Error()}
}

// The most of a spec, and of what failed, that a turn is given.
const (
	maxSpec     = 40000
	maxFailures = 8000
)

// A judgedEval is an eval as the judge is given it.
type judgedEval struct {
	ID    string   `json:"id"`
	Kind  string   `json:"kind"`
	Text  string   `json:"text"`
	Given []string `json:"given,omitempty"`
	When  []string `json:"when,omitempty"`
	Then  []string `json:"then,omitempty"`
}

// look gives the task of one turn: of the builder, the spec of the unit and
// the files of its worktree; of the judge, the evals that need judgment beside
// them. Neither is given the other's.
func (x *step) look(u *Unit, repo Repo) (any, error) {
	w, refused := x.opened(u, repo)
	if refused != nil {
		return refused, nil
	}
	spec := u.Spec
	if len(spec) > maxSpec {
		return stepRefusal{"too-large", fmt.Sprintf("the spec of %s is %d bytes, and a turn is given at most %d: cut the unit into parts", u.Unit, len(spec), maxSpec)}, nil
	}
	var hidden func(string) bool
	if !x.in.Judge {
		hidden = Hidden(x.all, u)
	}
	open := x.in.Open
	if x.in.Patch {
		own, err := x.own(u, repo, w)
		if err != nil {
			return nil, err
		}
		// What was asked for first: it is not crowded out by the rest.
		open = slices.Concat(open, own)
	}
	view, err := repo.View(w, u.Path, open, hidden)
	if err != nil {
		return stepRefusal{"work", err.Error()}, nil
	}
	task := struct {
		Task     string       `json:"task"`
		Unit     string       `json:"unit"`
		Path     string       `json:"path"`
		Language string       `json:"language"`
		Spec     string       `json:"spec"`
		Evals    []judgedEval `json:"evals,omitempty"`
		Failures string       `json:"failures,omitempty"`
		Findings []Finding    `json:"findings,omitempty"`
		View
	}{Task: "build", Unit: u.Unit, Path: u.Path, Language: u.Language, Spec: spec, View: view}
	if x.in.Judge {
		task.Task = "judge"
		for _, e := range u.Evals {
			if e.Method == ByJudge {
				task.Evals = append(task.Evals, judgedEval{e.ID, e.Kind, e.Text, e.Given, e.When, e.Then})
			}
		}
	} else {
		if task.Failures = x.in.Failures; len(task.Failures) > maxFailures {
			task.Failures = strings.ToValidUTF8(task.Failures[:maxFailures], "")
		}
		if x.in.Patch {
			task.Task, task.Findings = "patch", x.in.Findings
		}
	}
	b, err := json.Marshal(task)
	if err != nil {
		return nil, err
	}
	// The names of the files of this turn, which a judge's pass is kept with.
	given := []string{}
	for _, f := range view.Opened {
		given = append(given, f.Path)
	}
	return map[string]any{"task": string(b), "given": given}, nil
}

// write does what the builder's reply says, in its worktree.
func (x *step) write(u *Unit, repo Repo) (any, error) {
	w, refused := x.opened(u, repo)
	if refused != nil {
		return refused, nil
	}
	not, err := repo.Apply(w, x.in.Write, x.in.Delete)
	if err != nil {
		return nil, err
	}
	return map[string]any{"not_written": not}, nil
}

// take reads the builder's work as a tree: the files of the worktree, as a
// change to the commit checked out there, which the answer gives as the base
// of check and commit.
func (x *step) take(u *Unit, repo Repo) (any, error) {
	w, refused := x.opened(u, repo)
	if refused != nil {
		return refused, nil
	}
	tree, files, err := repo.Snapshot(w.Path, w.Head)
	if err != nil {
		return stepRefusal{"work", err.Error()}, nil
	}
	// The evals whose commands the run now runs on it.
	run := []string{}
	for _, e := range commandEvals(u) {
		run = append(run, e.ID)
	}
	return map[string]any{"unit": u.Unit, "tree": tree, "base": w.Head, "files": files, "run": run}, nil
}

// conflict answers a merge that failed.
func (x *step) conflict(err error) (any, error) {
	var c *ConflictError
	if errors.As(err, &c) {
		return stepRefusal{"conflict", c.Error()}, nil
	}
	return nil, err
}

// commandEvals is the evals of a unit that are run by commands.
func commandEvals(u *Unit) []Eval {
	var out []Eval
	for _, e := range u.Evals {
		if e.Method == ByCommand {
			out = append(out, e)
		}
	}
	return out
}

// running takes the project's lock of the steps that run commands: shared by
// such a step, or alone, to know that none is left. It waits until ctx ends.
func (x *step) running(ctx context.Context, how int) (func(), error) {
	unlock, err := x.flock(ctx, ".running", how)
	if ctx.Err() != nil {
		err = errors.New("a step of the build is still running commands")
	}
	return unlock, err
}

// lock is the project's lock of the steps that write a branch or the results.
func (x *step) lock(ctx context.Context) (func(), error) {
	return x.flock(ctx, ".lock", syscall.LOCK_EX)
}

func (x *step) flock(ctx context.Context, suffix string, how int) (func(), error) {
	dir := filepath.Join(x.t.Home, buildsDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, x.u.Project.ID+suffix), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil // closing releases the lock
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

var errStopped = errors.New("the step was stopped")

// runEvals runs the commands of evals on a commit, each eval in a worktree that
// is removed again. The worktrees are this call's alone: a step that was cut
// off and still runs does not share them. When ctx ends, no further command is
// started.
func (x *step) runEvals(ctx context.Context, repository string, repo Repo, commit string, evals []Eval) ([]Outcome, error) {
	results := []Outcome{}
	if len(evals) == 0 {
		return results, nil
	}
	if err := x.slot(repository, evals); err != nil {
		return nil, err
	}
	unlock, err := x.running(ctx, syscall.LOCK_SH)
	if err != nil {
		return nil, err
	}
	defer unlock()
	temp, err := x.checkFolder()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temp)
	dir := filepath.Join(temp, "tree")
	limit, err := x.limits(repository)
	if err != nil {
		return nil, err
	}
	for _, e := range evals {
		if ctx.Err() != nil {
			return nil, errStopped
		}
		// A worktree of its own for each eval: none sees what another wrote.
		if err := repo.AddWorktree(dir, commit); err != nil {
			return nil, err
		}
		results = append(results, RunCommands(ctx, dir, e, limit))
		if err := repo.RemoveWorktree(dir); err != nil {
			return nil, err
		}
	}
	if ctx.Err() != nil {
		return nil, errStopped
	}
	return results, nil
}

// check runs the commands of the unit's evals on the work as it would be
// committed, in worktrees that are removed again, so that nothing a command
// writes is committed. It answers the tree it checked.
func (x *step) check(u *Unit, repo Repo) (any, error) {
	ctx, done := signals(x.ctx)
	defer done()
	results, checked := []Outcome{}, ""
	if commands := commandEvals(u); len(commands) > 0 {
		tip, err := x.tip(u.Repository)
		if err != nil {
			return nil, err
		}
		if checked, err = repo.Merge(x.in.Base, tip, x.in.Tree); err != nil {
			return x.conflict(err)
		}
		candidate, err := repo.CommitTree(checked, tip, "check")
		if err != nil {
			return nil, err
		}
		if results, err = x.runEvals(ctx, u.Repository, repo, candidate, commands); err != nil {
			return nil, err
		}
	}
	return map[string]any{"unit": u.Unit, "tree": x.in.Tree, "checked": checked, "results": results}, nil
}

// outcomes is what settle and commit read.
type outcomes struct {
	Commands []Outcome `json:"commands"` // what check answered
	Checked  string    `json:"checked"`  // the tree check ran them on
	Verdicts []Outcome `json:"verdicts"` // the judge's
	Given    []string  `json:"given"`    // the files its turns were given
}

func settled(u *Unit, in outcomes) ([]Result, bool) {
	results, passed := Settle(u.Evals, in.Commands, in.Verdicts)
	if results == nil {
		results = []Result{}
	}
	return results, passed
}

func (x *step) settle(u *Unit) (any, error) {
	results, passed := settled(u, x.in.outcomes)
	return map[string]any{"passed": passed, "results": results}, nil
}

// commit adds a unit that passed to the branch, as one commit, or says that it
// is there. The branch moves in one step: there is all of it or nothing. When
// the branch moved since check, the commands run again on what would be
// committed.
func (x *step) commit(u *Unit, repo Repo) (any, error) {
	in := x.in.outcomes
	ctx, done := signals(x.ctx)
	defer done()
	for rechecked := x.in.Rechecked; ; rechecked = true {
		candidate, answer, err := x.commitOnce(u, repo, in, rechecked)
		if candidate == "" {
			return answer, err
		}
		if x.in.Split {
			tree, err := repo.Tree(candidate)
			if err != nil {
				return nil, err
			}
			evals := []string{}
			for _, e := range commandEvals(u) {
				evals = append(evals, e.ID)
			}
			return map[string]any{"recheck": candidate, "checked": tree, "evals": evals}, nil
		}
		if in.Commands, err = x.runEvals(ctx, u.Repository, repo, candidate, commandEvals(u)); err != nil {
			return nil, err
		}
		if in.Checked, err = repo.Tree(candidate); err != nil {
			return nil, err
		}
	}
}

// commitOnce commits and answers, or gives the commit that has to be checked
// first.
func (x *step) commitOnce(u *Unit, repo Repo, in outcomes, rechecked bool) (string, any, error) {
	unlock, err := x.lock(x.ctx)
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	var tip string
	fresh := false
	if x.in.Was == "" {
		tip, err = repo.Branch(x.in.Branch, x.in.Base)
	} else if tip, err = repo.Tip(x.in.Branch); err == nil {
		if fresh = tip == ""; fresh {
			tip = x.in.Base
		} else {
			tip, err = repo.Branch(x.in.Branch, x.in.Base)
		}
	}
	if err != nil {
		return "", stepRefusal{"branch", err.Error()}, nil
	}
	records, err := x.records(u.Repository, tip)
	if err != nil {
		return "", nil, err
	}
	done := func(commit string, already bool, results []Result) any {
		return map[string]any{"unit": u.Unit, "repository": u.Repository, "branch": x.in.Branch,
			"commit": commit, "already": already, "results": results}
	}
	var titles []string
	for _, f := range x.in.Findings {
		titles = append(titles, f.Title)
	}
	// A patch is there when the unit has a commit after the one it patched,
	// and that commit answers what this one does: not one a person amended.
	if r := records[u.ID]; r.Holds() && r.Commit != x.in.Was {
		ours := true
		if titles != nil {
			if ours, err = answers(x.ctx, repo.Dir, r.Commit, titles...); err != nil {
				return "", nil, err
			}
		}
		if ours {
			return "", done(r.Commit, true, r.Results), nil
		}
	}
	for _, name := range u.Waits {
		w := x.find(name)
		if _, refused := x.repo(w.Repository); refused != nil {
			return "", refused, nil
		}
		if is, err := x.held(w); err != nil {
			return "", nil, err
		} else if !is {
			return "", stepRefusal{"waits", u.Unit + " requires " + name + ", which is not built"}, nil
		}
	}
	results, passed := settled(u, in)
	// A unit whose work does not go on the branch: its results say why.
	not := func(kind, why string) any {
		for i := range results {
			if results[i].Status == StatusPass {
				results[i].Status, results[i].Detail = StatusSkip, "not committed: "+why
			}
		}
		return map[string]any{"refused": kind, "why": why, "results": results}
	}
	if !passed {
		if !rechecked {
			return "", stepRefusal{"failed", u.Unit + " has an eval that does not pass"}, nil
		}
		var said []string
		for _, r := range results {
			if r.Status == StatusFail {
				said = append(said, r.ID+": "+r.Detail)
			}
		}
		return "", not("merged", "with what others built since, an eval does not pass\n"+strings.Join(said, "\n")), nil
	}
	tree, err := repo.Merge(x.in.Base, tip, x.in.Tree)
	if err != nil {
		answer, err := x.conflict(err)
		return "", answer, err
	}
	// A judge's pass is of the tree the judge read, so it is not one of a commit
	// where others changed that code.
	before := records[u.ID].Files
	own, err := repo.Diff(x.in.Base, x.in.Tree)
	if err != nil {
		return "", nil, err
	}
	for name := range own {
		before = append(before, name)
	}
	mine := maps.Clone(records)
	mine[u.ID] = Built{Files: before, Read: in.Given}
	changed, err := x.changed(repo, u, mine, x.in.Tree, tree)
	if err != nil {
		return "", nil, err
	}
	for i, r := range results {
		judged := slices.ContainsFunc(u.Evals, func(e Eval) bool { return e.ID == r.ID && e.Method == ByJudge })
		if changed && judged && r.Status == StatusPass {
			results[i] = Result{ID: r.ID, Status: StatusSkip, Detail: "the code it was judged on changed before it was committed"}
		}
	}
	commit, err := repo.CommitTree(tree, tip, Message(u, results, tree, in.Given, titles))
	if err != nil {
		return "", nil, err
	}
	if len(commandEvals(u)) > 0 && tree != in.Checked {
		return commit, nil, nil
	}
	after, err := x.records(u.Repository, commit)
	if err != nil {
		return "", nil, err
	}
	for _, other := range x.all {
		if other != u && other.Repository == u.Repository && records[other.ID].Holds() && len(after[other.ID].Undone) > 0 {
			return "", not("undoes", "it removes or reverts what "+other.Unit+" built: "+strings.Join(after[other.ID].Undone, ", ")), nil
		}
	}
	// What the branch holds from here on is not recorded, also when the build
	// has recorded and this step was given up on.
	folder, err := x.folder()
	if err != nil {
		return "", nil, err
	}
	if err := os.Remove(filepath.Join(folder, recordedMark)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", nil, err
	}
	old := tip
	if fresh {
		old = "" // only when there is still no such branch
	}
	if err := repo.Move(x.in.Branch, commit, old); err != nil {
		return "", nil, err
	}
	return "", done(commit, false, results), nil
}

// A rerun is what a command eval did on the tip of a branch.
type rerun struct {
	at string
	Outcome
}

// changed reports whether code an eval of u is about differs between two
// commits or trees: a file the judge of u was given, a file u or a unit its evals
// are about owns by its path, or a file any build of one of those wrote. A
// unit with no path may be anywhere in its repository: any file that was there
// and is changed or gone counts for it.
func (x *step) changed(repo Repo, u *Unit, records map[string]Built, from, to string) (bool, error) {
	since, err := repo.Diff(from, to)
	if err != nil || len(since) == 0 {
		return false, err
	}
	for _, file := range records[u.ID].Read {
		if since[file] != "" {
			return true, nil
		}
	}
	about := []string{u.Unit}
	about = append(about, u.Covers...)
	for _, e := range slices.Concat(u.Evals, u.Shared) {
		about = append(about, e.Needs...)
	}
	for _, name := range about {
		w := x.find(name)
		if w.Repository != u.Repository {
			continue
		}
		for file, how := range since {
			if w.Path == "" {
				if how != "A" {
					return true, nil
				}
			} else if Owns(x.all, w, file) {
				return true, nil
			}
		}
		for _, file := range records[w.ID].Files {
			if since[file] != "" {
				return true, nil
			}
		}
	}
	return false, nil
}
