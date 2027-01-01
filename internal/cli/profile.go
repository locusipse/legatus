package cli

// Before `lgs build` starts its run, each repository whose commands it may run
// needs a profile that is current. One that is missing or out of date is
// drafted by the assessing step, a run of its own, and approved there.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/build"
	"github.com/locusipse/legatus/internal/profile"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

const (
	assessWork = "legatus/assess"
	// assessTurns is how many drafts of one profile the workflow asks a model
	// for at most, each at most turnUSD.
	assessTurns = 3
)

// An unprofiled is a repository a profile is to be drafted for.
type unprofiled struct {
	Name   string `json:"name"`
	Branch string `json:"branch"`
	Commit string `json:"commit"`
}

// profiles are those a build of answer runs with, by repository, and the
// repositories that have none that is current, each with why. notes are what
// is to be said of those found.
func profiles(ctx context.Context, answer build.Answer) (found map[string]profile.Entry, need []unprofiled, why, notes []string, err error) {
	commands := answer.Commands(true)
	if len(commands) == 0 {
		return nil, nil, nil, nil, nil
	}
	doc, err := profile.Load(answer.Project.Folder)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	found = map[string]profile.Entry{}
	for _, r := range answer.Repositories {
		// One that cannot be built from is refused by the plan.
		if len(commands[r.Name]) == 0 || r.Path == "" || r.Problem != "" || r.Base == "" {
			continue
		}
		// A build that goes on from a branch of an earlier one is of that branch,
		// not of the one that is checked out.
		branch := r.From
		if branch == "" {
			branch = profile.Branch(ctx, r.Path)
		}
		merged := ""
		if r.From != "" {
			merged = r.Head
		}
		f, err := doc.Find(ctx, r.Path, r.Name, branch, r.Base, merged)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		switch f.State {
		case profile.Current:
			found[r.Name] = f.Entry
			switch {
			case f.Entry.Branch != branch:
				notes = append(notes, fmt.Sprintf("the profile of %s is that of %s: %s has none of its own, so that one is used as it is and there is nothing to do", r.Name, onBranch(f.Entry.Branch), onBranch(branch)))
			case branch == "" && f.Entry.Commit != r.Base:
				notes = append(notes, fmt.Sprintf("the profile of %s is that made for a detached HEAD at %s", r.Name, tool.Line(f.Entry.Commit[:min(12, len(f.Entry.Commit))], tool.MaxName)))
			}
			added, err := profile.Added(ctx, r.Path, r.Base, f.Entry)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			if len(added) > 0 {
				notes = append(notes, fmt.Sprintf("%s of %s: a build file that the profile was not drawn from. To have it drafted again, "+
					"add %s: \"\" to \"files\" of the entry for %s in %s: the entry stays until you approve a new one",
					tool.Line(strings.Join(added, ", "), tool.MaxName), r.Name, tool.Quoted(added[0]), onBranch(f.Entry.Branch), profile.Path(answer.Project.Folder)))
			}
			continue
		case profile.Missing:
			if f.Stale {
				why = append(why, fmt.Sprintf("the profile of %s under %s was made at a commit that is not of this branch", r.Name, onBranch(branch)))
			} else {
				why = append(why, fmt.Sprintf("there is no profile of %s yet", r.Name))
			}
		case profile.OutOfDate:
			why = append(why, fmt.Sprintf("the profile of %s is out of date: %s changed since it was made",
				r.Name, tool.Line(strings.Join(f.Changed, ", "), tool.MaxName)))
		}
		need = append(need, unprofiled{r.Name, branch, r.Base})
	}
	return found, need, why, notes, nil
}

// ended reads into what a run finished with, and reports whether it has.
func ended(ctx context.Context, c *run.Client, id string, into any) bool {
	said, err := c.Result(context.WithoutCancel(ctx), id)
	return err == nil && said != nil && json.Unmarshal(said, into) == nil
}

// cents rounds an amount down to whole cents.
func cents(usd float64) float64 { return math.Floor(usd*100+1e-6) / 100 }

func profilesOf(n int) string {
	if n == 1 {
		return "the profile"
	}
	return fmt.Sprintf("%d profiles", n)
}

// onBranch names a branch in a line, also none.
func onBranch(name string) string {
	if name == "" {
		return "a detached HEAD"
	}
	return "branch " + tool.Line(name, tool.MaxName)
}

// profiled gives the profiles a build of a project runs with, and first has
// those drafted and approved that are missing or out of date. It reports
// whether the build may start. reread reads the design and the repositories
// again.
//
// settle keeps that a draft an earlier command left has been paid: it is called
// when the build that pays it starts.
//
// What the drafts cost is taken from maxUSD, which is the whole of what the
// command may spend: spent says how much of it is gone. They never get so much
// of it that no build could follow. A run says what it cost when it has ended:
// no build starts before, and one that was left is paid by the command that
// starts the build after it.
func (a *app) profiled(ctx context.Context, c *run.Client, project string, answer build.Answer, reread func() (build.Answer, error), env map[string]string, maxUSD float64) (_ map[string]profile.Entry, ready bool, spent float64, settle func() error, _ error) {
	settle = func() error { return nil }
	req := run.Request{Workflow: assessWork, Work: "assess:" + project, Needs: needBuild, Hosts: []string{"claude"}}
	// drafted adds what the run id cost, also when it ended badly, and reports
	// whether it has ended. One that has not is left for a later command, with
	// what is owed before it.
	drafted := func(id string) (bool, error) {
		if on, err := c.Active(context.WithoutCancel(ctx), req); err != nil || on == id {
			return false, errors.Join(err, c.Owe(req, id, spent))
		}
		var cost struct {
			USD float64 `json:"cost_usd"`
		}
		if ended(ctx, c, id, &cost) {
			spent += cost.USD
			a.say("drafting cost $%.2f of the limit of $%.2f: $%.2f is left", spent, maxUSD, cents(math.Max(maxUSD-spent, 0)))
		}
		return true, nil
	}
	left := func(id string) {
		a.say("no build was started: what drafting costs is known when its run has ended. Answer what it asks, "+
			"then run lgs build again, which takes the cost off its limit; '%s --stop' stops the draft", run.ComeBack(id))
	}
	// What an earlier command drafted and left comes first.
	earlier, spent, err := c.Unpaid(req)
	if err != nil {
		return nil, false, 0, settle, err
	}
	if earlier != "" {
		joined, followed := c.Join(ctx, req)
		done, err := drafted(earlier)
		if err := errors.Join(followed, err); err != nil {
			return nil, false, spent, settle, err
		}
		if !done {
			left(earlier)
			return nil, false, spent, settle, nil
		}
		if joined {
			if answer, err = reread(); err != nil {
				return nil, false, spent, settle, err
			}
			if answer.Refused != "" {
				return nil, false, spent, settle, fmt.Errorf("%s; no build was started", answer.Why)
			}
		}
	}
	found, need, why, notes, err := profiles(ctx, answer)
	if err != nil {
		return nil, false, spent, settle, err
	}
	if len(need) > 0 {
		for _, line := range why {
			a.say("%s: it is drafted now, and you approve it before the build is planned", line)
		}
		limit := cents(math.Min(maxUSD-spent-build.LeastBuildUSD, turnUSD*assessTurns*float64(len(need))))
		if least := build.LeastUSD * float64(len(need)); limit < least {
			return nil, false, spent, settle, fmt.Errorf("no build was started and no model was called: --max-cost %.2f USD is too small. "+
				"Drafting %s takes at least %.2f USD of it and the build then needs at least %.2f: the least that works is %.2f",
				maxUSD, profilesOf(len(need)), least, build.LeastBuildUSD, spent+least+build.LeastBuildUSD)
		}
		req.Input = map[string]any{"project": project, "repositories": need, "max_cost_usd": limit, "env": maps.Clone(env)}
		req.Limit = fmt.Sprintf("at most %d model turns a profile (%d to draft), each at most $%.2f, and $%.2f in all, taken from the limit of $%.2f: "+
			"the build may spend what is left of it",
			assessTurns, len(need), math.Min(turnUSD, limit), limit, maxUSD)
		id, started := c.StartRun(ctx, req)
		if id != "" {
			done, err := drafted(id)
			if done && err == nil {
				err = c.Paid(req, id)
			}
			if err := errors.Join(started, err); err != nil {
				return nil, false, spent, settle, err
			}
			if !done {
				left(id)
				return nil, false, spent, settle, nil
			}
		}
		if started != nil {
			return nil, false, spent, settle, started
		}
		// The approval can wait a day: a profile has to be current for what is
		// there to build now. It is not drafted again here, so nothing loops.
		if answer, err = reread(); err != nil {
			return nil, false, spent, settle, err
		}
		if answer.Refused != "" {
			return nil, false, spent, settle, fmt.Errorf("%s; no build was started", answer.Why)
		}
		if found, need, why, notes, err = profiles(ctx, answer); err != nil {
			return nil, false, spent, settle, err
		}
		if len(need) > 0 {
			var names []string
			for _, n := range need {
				names = append(names, n.Name)
			}
			for _, line := range why {
				a.say("%s", line)
			}
			return nil, false, spent, settle, fmt.Errorf("no build was started: there is no approved profile of %s yet: run lgs build again to have it drafted, or write it in %s",
				strings.Join(names, ", "), profile.Path(answer.Project.Folder))
		}
	}
	if earlier != "" {
		settle = func() error { return c.Paid(req, earlier) }
	}
	for _, line := range notes {
		a.say("%s", line)
	}
	return found, true, spent, settle, nil
}

func (a *app) assessStep(ctx context.Context, name string) error {
	t, err := buildTools()
	if err != nil {
		return err
	}
	return profile.Step(ctx, name, os.Stdin, a.stdout, func(ctx context.Context, project string) (profile.Design, error) {
		answer, err := t.Units(ctx, project, "", nil)
		if err != nil {
			return profile.Design{}, err
		}
		if answer.Refused != "" {
			return profile.Design{}, fmt.Errorf("the design cannot be read: %s", answer.Why)
		}
		d := profile.Design{Folder: answer.Project.Folder, Repositories: map[string]string{}, Commands: answer.Commands(false)}
		for _, r := range slices.DeleteFunc(slices.Clone(answer.Repositories), func(r build.Repository) bool { return r.Problem != "" }) {
			d.Repositories[r.Name] = r.Path
		}
		return d, nil
	})
}
