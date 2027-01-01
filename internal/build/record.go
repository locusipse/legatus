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

// buildRunner names the results a build writes. A pass it loaded before is of a
// commit that may be gone.
const buildRunner = "lgs build"

// recordedMark is the file in a build's folder that says its commits have their
// results in forma.
const recordedMark = "recorded"

// Apart is why forma does not run an accept line of a feature whose units are
// in more than one repository.
const Apart = "it is about units in more than one repository, and no build has their code in one place"

// record gives forma the results of the build; in.Results holds what failed or
// was skipped of the units that were not committed. The commands of every unit
// built before the tip run again on it first.
func (x *step) record() (any, error) {
	ctx, done := signals(x.ctx)
	defer done()
	ran, err := reruns(x.in.Ran)
	if err != nil {
		return nil, err
	}
	var run []toRun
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
		var of []evalRef // a unit that has each
		for _, u := range x.all {
			at := records[u.ID]
			// Only what the question listed: what counts as built can have changed
			// since, as by a merge in a repository the build does not use.
			if u.Repository != r.Name || !at.Holds() || at.Commit == tip && !at.Amended || !slices.Contains(x.in.Only, u.Unit) {
				continue
			}
			evals, err := x.evals(u)
			if err != nil {
				return nil, err
			}
			for _, e := range evals {
				if e.Method == ByCommand && !slices.ContainsFunc(again, func(o Eval) bool { return o.ID == e.ID }) {
					again, of = append(again, e), append(of, evalRef{u.Unit, e.ID})
				}
			}
		}
		if x.in.Split {
			if len(again) > 0 {
				run = append(run, toRun{r.Name, tip, of})
			}
			continue
		}
		results, err := x.runEvals(ctx, r.Name, repo, tip, again)
		if err != nil {
			return nil, err
		}
		for _, o := range results {
			ran[o.ID] = rerun{tip, o}
		}
	}
	// The workflow runs them and asks again, with what they did.
	if x.in.Ran == nil && len(run) > 0 {
		return map[string]any{"run": run}, nil
	}
	unlock, err := x.lock(x.ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	answer, err := x.recorded(x.in.Results, ran)
	if err != nil {
		return nil, err
	}
	folder, err := x.folder()
	if err != nil {
		return nil, err
	}
	// No folder is left to tidy when the build made no worktree.
	if _, err := os.Stat(folder); err == nil {
		if err := os.WriteFile(filepath.Join(folder, recordedMark), nil, 0o600); err != nil {
			return nil, err
		}
	}
	if answer["outdated"], err = x.outdated(ctx); err != nil {
		return nil, err
	}
	return answer, nil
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
	built, broken, commits := []string{}, []string{}, map[string]string{}
	// The commit of each repository whose code the results are of, also of one
	// with no unit built: a commit made there since a question is seen by it.
	tips := map[string]string{}
	for _, r := range x.u.Repositories {
		tip, err := x.tip(r.Name)
		if err != nil {
			return nil, err
		}
		if tip != "" {
			tips[r.Name] = tip
		}
	}
	for _, u := range x.all {
		repo, refused := x.repo(u.Repository)
		r := records[u.ID]
		if refused != nil || !r.Holds() {
			continue
		}
		tip, err := x.tip(u.Repository)
		if err != nil {
			return nil, err
		}
		built, commits[u.Unit], tips[u.Repository] = append(built, u.Unit), r.Commit, tip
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
			case evals[i].Method == ByJudge && x.checked(result.ID, tip) != nil:
				now := x.checked(result.ID, tip)
				result.Status, result.Detail = now.Status, now.Detail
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
	// Read again now, under the lock: another runner may have loaded results
	// while the commands ran.
	now, err := x.t.Units(x.ctx, x.in.Project, "", nil)
	switch {
	case err != nil:
		return nil, err
	case now.Refused != "":
		return nil, errors.New(now.Why)
	case now.Graph != x.u.Graph:
		return nil, errChanged
	}
	if old := now.Results; old != nil && old.Graph == x.u.Graph {
		for _, r := range old.Results {
			if never[r.ID] && r.Status != StatusSkip {
				found[r.ID] = r
			} else if _, ok := found[r.ID]; !ok && (old.Runner != buildRunner || r.Status != StatusPass) {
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
		"fail": counts[StatusFail], "skip": counts[StatusSkip], "built": built, "commits": commits, "broken": broken, "tips": tips}, nil
}

// A rejudged is what a judge found of an eval of a unit that was checked after
// a unit it requires was patched, on the commit At.
type rejudged struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	At     string `json:"at"`
}

// checked is what was last found of an eval by a judge on the commit at, or nil.
func (x *step) checked(id, at string) *rejudged {
	for i := len(x.in.Rejudged) - 1; i >= 0; i-- {
		if r := &x.in.Rejudged[i]; r.ID == id && r.At == at && (r.Status == StatusPass || r.Status == StatusFail) {
			return r
		}
	}
	return nil
}

// clean removes the worktrees of the build. The branch and its commits stay.
func (x *step) clean() (any, error) {
	unlock, err := x.lock(x.ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	removed, kept, err := x.cleaned()
	return map[string]any{"removed": removed, "kept": kept}, err
}

// cleaned removes the worktrees under the build's folder, and the folder. A
// copy that a command still works in is kept, with the folder. It needs no design: each worktree says which repository it is of. The caller
// holds the project's lock.
//
// No link is followed: a person or an eval's command can put one in the folder,
// and git would remove the working tree it points at. Only a real folder that
// its repository lists, at that very path, as a working tree with no branch is
// removed with git; the folder's removal takes a link and not what it names.
func (x *step) cleaned() (removed, kept []string, err error) {
	folder, err := x.folder()
	if err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	removed, kept = []string{}, []string{}
	for _, e := range entries {
		dir := filepath.Join(folder, e.Name())
		if strings.HasPrefix(e.Name(), "check-") {
			dir = filepath.Join(dir, "tree")
		}
		if !realFolder(filepath.Join(folder, e.Name())) || !realFolder(dir) {
			continue
		}
		// Held until the folder is gone, whatever git still knows of it.
		if strings.HasPrefix(e.Name(), "check-") {
			release, ok := x.free(dir)
			if !ok {
				kept = append(kept, dir)
				continue
			}
			defer release()
		}
		repo, ok := linkedCopy(dir)
		if !ok {
			continue // no working tree of a build's: the folder is removed below
		}
		if err := repo.RemoveWorktree(dir); err != nil {
			continue // it stays, and the folder's removal says so
		}
		removed = append(removed, dir)
	}
	if len(kept) > 0 {
		return removed, kept, nil
	}
	if removeAll(folder) != nil {
		kept = append(kept, folder)
	}
	return removed, kept, nil
}

// linkedCopy is the repository of dir, when it is a working tree of a build's:
// one its repository lists at that very path, with no branch.
func linkedCopy(dir string) (Repo, bool) {
	// Without it git would answer for a repository above the folder.
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return Repo{}, false
	}
	list, err := (Repo{Dir: dir}).Worktrees()
	if err != nil || !slices.ContainsFunc(list, func(w Worktree) bool { return w.Path == dir && !w.Main && w.Branch == "" }) {
		return Repo{}, false
	}
	return Repo{Dir: list[0].Path}, true
}

// realFolder reports whether a path is a folder itself, and no link to one.
func realFolder(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// Left reports whether a build of the project left worktrees behind.
func (t Tools) Left(project string) bool {
	entries, err := os.ReadDir(filepath.Join(t.Home, buildsDir, project))
	return err == nil && len(entries) > 0
}

// Tidy records what the commits of a build hold, when the build did not, and
// removes its worktrees, when a build that ended early left any. It waits for a
// step that still runs commands. The worktrees are removed also when the
// results cannot be recorded, as for a design that does not lint. The caller
// makes sure that no build of the project is active.
func (t Tools) Tidy(ctx context.Context, project string) error {
	entries, err := os.ReadDir(filepath.Join(t.Home, buildsDir, project))
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(entries) == 0 {
		return nil
	} else if err != nil {
		return err
	}
	x := &step{t: t, ctx: ctx, in: stepInput{Project: project}}
	x.u.Project.ID = project
	left := func(err error) error {
		return fmt.Errorf("its worktrees are still there, and lgs build removes them: %w", err)
	}
	alone, err := x.running(ctx, syscall.LOCK_EX)
	if err != nil {
		return left(err)
	}
	alone()
	unlock, err := x.lock(ctx)
	if err != nil {
		return left(err)
	}
	defer unlock()
	refused, loadErr := x.load("", "")
	if loadErr == nil && refused != nil {
		loadErr = errors.New(refused.Why)
	}
	var unrecorded error
	stayed := []string{}
	for _, e := range entries {
		// The folder of a branch is its name with a dash for the slash.
		number, ok := strings.CutPrefix(e.Name(), strings.ReplaceAll(BranchPrefix, "/", "-"))
		if !ok {
			continue
		}
		x.in.Branch, x.built = BranchPrefix+number, map[string]map[string]Built{}
		x.u.Project.ID = project
		folder, err := x.folder()
		if err != nil {
			return left(err)
		}
		if _, err := os.Stat(filepath.Join(folder, recordedMark)); err != nil {
			err = loadErr
			if err == nil {
				_, err = x.recorded(nil, nil)
			}
			if err != nil {
				unrecorded = fmt.Errorf("the results of %s were not recorded: %w", x.in.Branch, err)
			}
		}
		// What one build's folder keeps is no reason to leave the others.
		_, kept, err := x.cleaned()
		if err != nil {
			return left(err)
		}
		stayed = append(stayed, kept...)
	}
	if len(stayed) > 0 {
		return left(fmt.Errorf("a command may still be working in %s, or it cannot be removed", strings.Join(stayed, ", ")))
	}
	return unrecorded
}
