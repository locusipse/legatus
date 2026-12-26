package build

// What a build leaves in forma: the results, of the code that is at the end of
// its branches. And what it leaves in the repositories, which is its branches
// alone.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// buildRunner names the results a build writes; buildRunners those a build
// ever wrote, whose passes are of commits that may be gone.
const buildRunner = "lgs build"

var buildRunners = []string{buildRunner, "forma build"}

// Apart is why forma does not run an accept line of a feature whose units are
// in more than one repository.
const Apart = "it is about units in more than one repository, and no build has their code in one place"

// record gives forma the results of the build; in.Results holds what failed or
// was skipped of the units that were not committed. The commands of every unit
// built before the tip run again on it first.
func (x *step) record() (any, error) {
	ctx, done := signals(x.ctx)
	defer done()
	ran := map[string]rerun{}
	records, err := x.records("", "")
	if err != nil {
		return nil, err
	}
	for _, r := range x.u.Repositories {
		repo, refused := x.repo(r.Name)
		if refused != nil || !slices.ContainsFunc(x.all, func(u *Unit) bool { return u.Repository == r.Name }) {
			continue
		}
		tip, err := x.tip(r.Name)
		if err != nil {
			return nil, err
		}
		var again []Eval
		for _, u := range x.all {
			at := records[u.ID]
			if u.Repository != r.Name || !at.holds() || at.Commit == tip && !at.Amended || x.in.Only != nil && !slices.Contains(x.in.Only, u.Unit) {
				continue
			}
			evals, err := x.evals(u)
			if err != nil {
				return nil, err
			}
			for _, e := range evals {
				if e.Method == ByCommand && !slices.ContainsFunc(again, func(o Eval) bool { return o.ID == e.ID }) {
					again = append(again, e)
				}
			}
		}
		results, err := x.runEvals(ctx, repo, tip, again)
		if err != nil {
			return nil, err
		}
		for _, o := range results {
			ran[o.ID] = rerun{tip, o}
		}
	}
	unlock, err := x.lock(x.ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return x.recorded(x.in.Results, ran)
}

// recorded loads the results. A pass comes only from a commit that is there,
// and holds only for the code at the tip: a command's that ran there, a
// judge's while what it judged is unchanged. The caller holds the project's lock.
func (x *step) recorded(failures []Outcome, ran map[string]rerun) (map[string]any, error) {
	found := map[string]Result{}
	// An accept line can have a result from several units: a fail says most,
	// then a pass.
	rank := map[string]int{StatusSkip: 1, StatusPass: 2, StatusFail: 3}
	records, err := x.records("", "")
	if err != nil {
		return nil, err
	}
	built, broken := []string{}, []string{}
	for _, u := range x.all {
		repo, refused := x.repo(u.Repository)
		r := records[u.ID]
		if refused != nil || !r.holds() {
			continue
		}
		tip, err := x.tip(u.Repository)
		if err != nil {
			return nil, err
		}
		built = append(built, u.Unit)
		stale, err := x.changed(repo, u, records, r.Commit, tip)
		if err != nil {
			return nil, err
		}
		evals, err := x.evals(u)
		if err != nil {
			return nil, err
		}
		for _, result := range r.Results {
			i := slices.IndexFunc(evals, func(e Eval) bool { return e.ID == result.ID })
			if i < 0 {
				continue
			}
			o, again := ran[result.ID]
			switch {
			case evals[i].Method == NotRun:
				result.Status, result.Detail = StatusSkip, evals[i].Why
			case evals[i].Method == ByCommand && again && o.at == tip:
				// Also one that was skipped when the unit was committed.
				result.Status, result.Detail = o.Status, o.Detail
				if o.Status != StatusPass {
					why, _, _ := strings.Cut(o.Detail, "\n")
					broken = append(broken, fmt.Sprintf("On the final code an eval of %s does not pass: %s: %s", u.Unit, result.ID, why))
				}
			case result.Status != StatusPass:
			case r.Amended && evals[i].Method == ByJudge:
				result.Status, result.Detail = StatusSkip, "its commit was changed after the build"
			case evals[i].Method == ByJudge && stale:
				result.Status, result.Detail = StatusSkip, "the code it was judged on has changed since"
			case evals[i].Method == ByCommand && (r.Commit != tip || r.Amended):
				result.Status, result.Detail = StatusSkip, "not run again on the code of the branch"
			}
			if rank[result.Status] > rank[found[result.ID].Status] {
				found[result.ID] = result
			}
		}
	}
	for _, o := range failures {
		if (o.Status == StatusFail || o.Status == StatusSkip) && rank[found[o.ID].Status] != rank[StatusPass] &&
			rank[o.Status] > rank[found[o.ID].Status] {
			found[o.ID] = Result{ID: o.ID, Status: o.Status, Detail: o.Detail, Measured: o.Measured}
		}
	}
	// What was loaded before of this graph stays, except a pass of an earlier
	// build: the commit it was of may be gone. A result of an eval that no build
	// can run is always another runner's, and only a new load replaces it.
	never := map[string]bool{}
	for _, u := range x.all {
		for _, e := range u.Evals {
			never[e.ID] = e.Method == NotRun
		}
	}
	for _, id := range x.u.Unowned {
		never[id] = true
	}
	if old := x.u.Results; old != nil && old.Graph == x.u.Graph {
		for _, r := range old.Results {
			if never[r.ID] && r.Status != StatusSkip {
				found[r.ID] = r
			} else if _, ok := found[r.ID]; !ok && (!slices.Contains(buildRunners, old.Runner) || r.Status != StatusPass) {
				found[r.ID] = r
			}
		}
	}
	for _, id := range x.u.Unowned {
		if _, ok := found[id]; !ok {
			found[id] = Result{ID: id, Status: StatusSkip, Detail: "its node is no unit, so no build runs it"}
		}
	}
	// Said over any other reason for a skip: building does not mend it.
	for _, u := range x.all {
		for _, e := range u.Evals {
			if r, ok := found[e.ID]; e.Why == Apart && (!ok || r.Status == StatusSkip) {
				found[e.ID] = Result{ID: e.ID, Status: StatusSkip, Detail: Apart}
			}
		}
	}
	results := Loaded{Forma: "results", Version: 1, Graph: x.u.Graph, Runner: buildRunner, Results: []Result{}}
	counts := map[string]int{StatusPass: 0, StatusFail: 0, StatusSkip: 0}
	// In the order of the plan, then of what no unit owns.
	var order []string
	for _, u := range x.all {
		for _, e := range u.Evals {
			order = append(order, e.ID)
		}
	}
	for _, id := range append(order, x.u.Unowned...) {
		if r, ok := found[id]; ok {
			results.Results = append(results.Results, r)
			counts[r.Status]++
			delete(found, id)
		}
	}
	if len(results.Results) > 0 {
		if err := x.t.results(x.ctx, x.u.Project.Folder, results); err != nil {
			return nil, err
		}
	}
	return map[string]any{"loaded": len(results.Results), "pass": counts[StatusPass],
		"fail": counts[StatusFail], "skip": counts[StatusSkip], "built": built, "broken": broken}, nil
}

// clean removes the worktrees of the build. The branch and its commits stay.
func (x *step) clean() (any, error) {
	unlock, err := x.lock(x.ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	removed, err := x.cleaned()
	return map[string]any{"removed": removed}, err
}

// cleaned removes the worktrees under the build's folder. The caller holds the
// project's lock.
func (x *step) cleaned() ([]string, error) {
	folder, err := x.folder()
	if err != nil {
		return nil, err
	}
	removed := []string{}
	for _, r := range x.u.Repositories {
		if r.Path == "" {
			continue
		}
		repo := Repo{Dir: r.Path}
		worktrees, err := repo.Worktrees()
		if err != nil {
			return nil, err
		}
		for _, w := range worktrees {
			if w.Main || w.Branch != "" || !strings.HasPrefix(w.Path, folder+string(filepath.Separator)) {
				continue
			}
			if err := repo.RemoveWorktree(w.Path); err != nil {
				return nil, err
			}
			removed = append(removed, w.Path)
		}
	}
	return removed, os.RemoveAll(folder)
}

// Left reports whether a build of the project left worktrees behind.
func (t Tools) Left(project string) bool {
	entries, err := os.ReadDir(filepath.Join(t.Home, buildsDir, project))
	return err == nil && len(entries) > 0
}

// Tidy records what the commits of a build hold and removes its worktrees,
// when a build that ended early left any. It waits for a step that still runs
// commands. The caller makes sure that no build of the project is active.
func (t Tools) Tidy(ctx context.Context, project string) error {
	entries, err := os.ReadDir(filepath.Join(t.Home, buildsDir, project))
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(entries) == 0 {
		return nil
	} else if err != nil {
		return err
	}
	x := &step{t: t, ctx: ctx, in: stepInput{Project: project}}
	refused, err := x.load("", "")
	switch {
	case err != nil:
		return err
	case refused != nil:
		return errors.New(refused.Why)
	}
	alone, err := x.running(ctx, syscall.LOCK_EX)
	if err != nil {
		return err
	}
	alone()
	unlock, err := x.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	for _, e := range entries {
		// The folder of a branch is its name with a dash for the slash.
		number, ok := strings.CutPrefix(e.Name(), strings.ReplaceAll(BranchPrefix, "/", "-"))
		if !ok {
			continue
		}
		x.in.Branch, x.built = BranchPrefix+number, map[string]map[string]Built{}
		if _, err := x.recorded(nil, nil); err != nil {
			return err
		}
		if _, err := x.cleaned(); err != nil {
			return err
		}
	}
	return nil
}
