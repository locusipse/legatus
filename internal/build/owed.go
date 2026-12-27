package build

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/locusipse/legatus/internal/tool"
)

// What a branch owes is told here and nowhere else, from three things: the
// latest completed review whose commits are in the branch's history, the
// commits of the branch, and what the recorded builds say they followed up. It
// is owed until it leaves for one of these reasons:
//
//   - a finding, when a patch of it is on the branch: the next completed review
//     says whether it is there;
//   - a finding, when the design changed for a unit it names;
//   - a finding, when a person has committed since and the next reviewer, who is
//     asked of it by name, says that it is gone;
//   - a patch, when the units that require the patched one were checked and
//     passed or were built again, or when the patched unit's design changed.
//
// A branch is ready only when it owes nothing and the review's other rules hold.

// Owed is what a branch owes: findings, and patches that are not followed up.
type Owed struct {
	Stays []Finding // stays whatever a later reviewer says
	Asked []Finding // a person's commits came since: the reviewer may say it is gone
	// The patched units whose dependents are not all checked.
	Patches []OwedPatch
}

// An OwedPatch is a unit with a patch that was not followed up.
type OwedPatch struct {
	Unit, Commit string // its newest such commit
	// Whether it is known to have changed what the unit gives: else it is asked.
	Changed bool
}

// A commit is one of a branch, as far as what is owed depends on it.
type commit struct {
	hash, unit, key string   // unit is its ID, "" for a commit a person made
	findings        []string // the titles it answers, quoted
}

// since is what a repository's branch got after the commit a review read.
type since struct {
	rewritten bool // that commit is not in the branch
	commits   []commit
}

// owedFindings sorts the findings of a review, whose units had the keys of then,
// by what has happened since. One that a patch answers is in neither list.
func owedFindings(findings []Finding, then map[string]string, units []*Unit, history map[string]since) (stays, asked []Finding) {
	now := map[string]*Unit{}
	for _, u := range units {
		now[u.Unit] = u
	}
	for _, f := range findings {
		var of []string // the repositories of its units
		changed := false
		for _, name := range f.Units {
			u := now[name]
			if key := then[name]; key != "" && (u == nil || u.Key != key) {
				changed = true
			}
			if u != nil {
				of = append(of, u.Repository)
			}
		}
		if changed {
			continue
		}
		patched, person := false, false
		for repository, s := range history {
			if len(of) > 0 && !slices.Contains(of, repository) {
				continue
			}
			person = person || s.rewritten || slices.ContainsFunc(s.commits, func(c commit) bool { return c.unit == "" })
			if f.Kind == KindCode && len(f.Units) == 1 && now[f.Units[0]] != nil && !s.rewritten {
				title := strconv.Quote(tool.Line(f.Title, maxTitle))
				patched = patched || slices.ContainsFunc(s.commits, func(c commit) bool {
					return c.unit == now[f.Units[0]].ID && slices.Contains(c.findings, title)
				})
			}
		}
		switch {
		case patched:
		case person:
			asked = append(asked, f)
		default:
			stays = append(stays, f)
		}
	}
	return stays, asked
}

// owedPatches are the units that others require whose commits, newest first in
// logs, hold a patch that no recorded build followed up. gave are the patches
// known to have changed what their unit gives.
func owedPatches(units []*Unit, logs map[string][]commit, followed, gave []string) []OwedPatch {
	var out []OwedPatch
	for _, u := range units {
		if !u.Built.holds() || !slices.ContainsFunc(units, func(w *Unit) bool { return w.Built.holds() && slices.Contains(w.Waits, u.Unit) }) {
			continue
		}
		var patches []string
		for _, c := range logs[u.Repository] {
			if c.unit != u.ID {
				continue
			}
			// What an earlier design of the unit was patched for is not owed.
			if c.key != u.Key || slices.Contains(followed, c.hash) {
				break
			}
			if len(c.findings) > 0 {
				patches = append(patches, c.hash)
			}
		}
		if len(patches) == 0 {
			continue
		}
		// Of two patches it is not asked about each: they count as a change.
		changed := len(patches) > 1 || slices.ContainsFunc(patches, func(c string) bool { return slices.Contains(gave, c) })
		out = append(out, OwedPatch{u.Unit, patches[0], changed})
	}
	return out
}

// Owes is what the branches of spans owe after the review prior, which is nil
// when none counts.
func (a Answer) Owes(ctx context.Context, prior *Recorded, spans []Span, followed, gave []string) (Owed, error) {
	var owed Owed
	logs, history := map[string][]commit{}, map[string]since{}
	for _, s := range spans {
		i := slices.IndexFunc(a.Repositories, func(r Repository) bool { return r.Name == s.Repository })
		if i < 0 {
			continue
		}
		dir := a.Repositories[i].Path
		log, err := commits(ctx, dir, s.From, s.Tip)
		if err != nil {
			return owed, err
		}
		logs[s.Repository] = log
		if prior == nil {
			continue
		}
		var after since
		if tip := prior.Tips[s.Repository]; tip != s.Tip {
			// A commit of a clone that is gone is in no history.
			in := objectName.MatchString(tip) && there(ctx, dir, tip)
			if in {
				if in, err = contained(ctx, dir, tip, s.Tip); err != nil {
					return owed, err
				}
			}
			if !in {
				after.rewritten = true
			} else if after.commits, err = commits(ctx, dir, tip, s.Tip); err != nil {
				return owed, err
			}
		}
		history[s.Repository] = after
	}
	if prior != nil {
		owed.Stays, owed.Asked = owedFindings(prior.Findings, prior.Keys, a.Units, history)
	}
	owed.Patches = owedPatches(a.Units, logs, followed, gave)
	return owed, nil
}

// Line says whether tips are of the work on the branches of spans: of it when
// one was never merged into what is checked out, and within its history when
// none was rewritten away.
func (a Answer) Line(ctx context.Context, tips map[string]string, spans []Span) (of, within bool, err error) {
	within = true
	for _, s := range spans {
		tip := tips[s.Repository]
		i := slices.IndexFunc(a.Repositories, func(r Repository) bool { return r.Name == s.Repository })
		if tip == "" || i < 0 {
			continue
		}
		dir := a.Repositories[i].Path
		if !objectName.MatchString(tip) || !there(ctx, dir, tip) {
			of, within = true, false
			continue
		}
		merged, err := contained(ctx, dir, tip, s.From)
		if err != nil {
			return false, false, err
		}
		in, err := contained(ctx, dir, tip, s.Tip)
		if err != nil {
			return false, false, err
		}
		of, within = of || !merged, within && in
	}
	return of, within, nil
}

// there reports whether a repository holds a commit.
func there(ctx context.Context, dir, hash string) bool {
	_, err := tool.GitRead(ctx, dir, nil, "--no-replace-objects", "cat-file", "-e", hash+"^{commit}")
	return err == nil
}

// commits are those of from..to, newest first, as their messages say them.
func commits(ctx context.Context, dir, from, to string) ([]commit, error) {
	log, err := tool.GitRead(ctx, dir, nil, "--no-replace-objects", "log", "-z", "--topo-order", "--format=%H%n%B", from+".."+to)
	if err != nil {
		return nil, fmt.Errorf("read %s: git log: %w", tool.Quoted(dir), err)
	}
	var out []commit
	for _, entry := range strings.Split(string(log), "\x00") {
		lines := strings.Split(entry, "\n")
		if lines[0] == "" {
			continue
		}
		c := commit{hash: lines[0]}
		for _, line := range lines[1:] {
			if v, ok := strings.CutPrefix(line, unitTrailer); ok {
				c.unit = v
			} else if v, ok := strings.CutPrefix(line, keyTrailer); ok {
				c.key = v
			} else if v, ok := strings.CutPrefix(line, findingTrailer); ok {
				c.findings = append(c.findings, v)
			}
		}
		out = append(out, c)
	}
	return out, nil
}
