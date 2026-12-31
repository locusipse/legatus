package build

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/tool"
)

// What a branch owes is told here and nowhere else, from three things: the
// latest completed review of the work, the commits of the branches, merged ones
// included, and what the recorded runs did to units. No workflow keeps a second
// account: a run passes on what it did, and what follows from it is decided
// here. It is owed until it leaves for one of these reasons:
//
//   - a finding, when a patch of it is on a branch: the next completed review
//     says whether it is there;
//   - a finding, when the design changed for a unit it names;
//   - a finding, when the units it names and what requires them are merged;
//   - a finding, when a person has committed since and the next reviewer, who is
//     asked of it by its ID, says that it is gone. One whose repositories are all
//     merged is asked of no reviewer, who could not look;
//   - a finding, when a person turned it down in Forma;
//   - a patch, when what it changed of the unit is nothing, as answered of that
//     very commit, or when every unit that requires the patched one was checked
//     with it, or when the patched unit's design changed, or when both are
//     merged;
//   - what was asked in Forma of its units, when it is decided and what follows
//     is made, or when the units and what requires them are merged.
//
// A branch is ready only when it owes nothing and the review's other rules hold.

// Owed is what a branch owes: findings, and patches that are not followed up.
type Owed struct {
	Stays []Finding // stays whatever a later reviewer says
	Asked []Finding // a person's commits came since: the reviewer may say it is gone
	// Those that a person turned down in Forma: they are owed no more, and said.
	Down []Finding
	// The names of what was asked in Forma: not decided, and decided to change the
	// design, which is not made.
	Open, Unfollowed []string
	// The patched units whose dependents are not all checked.
	Patches []OwedPatch
}

// An OwedPatch is a unit with a patch that was not followed up.
type OwedPatch struct {
	Unit, Commit string // its newest such commit
	// Whether it is known to have changed what the unit gives: else it is asked.
	Changed   bool
	Unchecked []string // the units that require it and were not checked with it
}

// Did is what a run of the unit workflow says it did to one unit.
type Did struct {
	Unit  string `json:"unit"`
	State string `json:"state"`
	// The commit it made, or was asked about.
	Commit string `json:"commit,omitempty"`
	// The answer to whether that commit changed what the unit gives to others,
	// when it was asked.
	Changed *bool `json:"changed,omitempty"`
	// The commit of each repository that the unit's evals were run on.
	On map[string]string `json:"at,omitempty"`
}

// Checked reports whether the unit's evals passed on the commits of On.
func (d Did) Checked() bool {
	return len(d.On) > 0 && (d.State == "holds" || d.State == "patched" || d.State == "built")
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

// identified gives each finding that has none an ID of its own.
func identified(findings []Finding) []Finding {
	out, last := slices.Clone(findings), lastID(findings)
	for i := range out {
		if out[i].ID == "" {
			last++
			out[i].ID = "F" + strconv.Itoa(last)
		}
	}
	return out
}

func lastID(findings []Finding) int {
	last := 0
	for _, f := range findings {
		if n, err := strconv.Atoi(strings.TrimPrefix(f.ID, "F")); err == nil {
			last = max(last, n)
		}
	}
	return last
}

// titled is how many of the findings a patch of a unit is told of have each
// title: a commit that answers a title answers them all only when it names it
// that often.
func titled(findings []Finding) map[string]map[string]int {
	out, n := map[string]map[string]int{}, map[string]int{}
	for _, f := range findings {
		if !fixable(f) || n[f.Units[0]] == maxPatched {
			continue
		}
		unit := f.Units[0]
		if out[unit] == nil {
			out[unit] = map[string]int{}
		}
		out[unit][strconv.Quote(tool.Line(f.Title, maxTitle))]++
		n[unit]++
	}
	return out
}

// owedFindings sorts the findings of a review, whose units had the keys of then,
// by what has happened since. One that a patch answers, or that names only what
// is merged, is in neither list. A reviewer is asked of one only when it can
// look: a repository of its units is among the reviewed.
func owedFindings(findings []Finding, then map[string]string, units []*Unit, merged map[string]bool,
	history map[string]since, reviewed map[string]bool) (stays, asked []Finding) {
	now := map[string]*Unit{}
	for _, u := range units {
		now[u.Unit] = u
	}
	titles := titled(findings)
	for _, f := range findings {
		var of []string // the repositories of its units
		changed, done := false, len(f.AskedAbout()) > 0
		for _, name := range f.AskedAbout() {
			u := now[name]
			if key := then[name]; key != "" && (u == nil || u.Key != key) {
				changed = true
			}
			if u != nil {
				of = append(of, u.Repository)
			}
			done = done && over(units, merged, name)
		}
		if changed || done {
			continue
		}
		patched, person := false, false
		for repository, s := range history {
			if len(of) > 0 && !slices.Contains(of, repository) {
				continue
			}
			person = person || s.rewritten || slices.ContainsFunc(s.commits, func(c commit) bool { return c.unit == "" })
			if fixable(f) && now[f.Units[0]] != nil && !s.rewritten {
				title := strconv.Quote(tool.Line(f.Title, maxTitle))
				patched = patched || slices.ContainsFunc(s.commits, func(c commit) bool {
					n := 0
					for _, t := range c.findings {
						if t == title {
							n++
						}
					}
					return c.unit == now[f.Units[0]].ID && n > 0 && n >= titles[f.Units[0]][title]
				})
			}
		}
		switch {
		case patched:
		case person && (len(of) == 0 || slices.ContainsFunc(of, func(r string) bool { return reviewed[r] })):
			asked = append(asked, f)
		default:
			stays = append(stays, f)
		}
	}
	return stays, asked
}

// over reports whether a unit is merged with all that requires it.
func over(units []*Unit, merged map[string]bool, name string) bool {
	return merged[name] && !slices.ContainsFunc(units, func(w *Unit) bool {
		return w.Built.Holds() && slices.Contains(w.Waits, name) && !merged[w.Unit]
	})
}

// decided takes out the findings that a person turned down, says of the others
// how they stand in Forma, and names what else waits there.
func (o *Owed) decided(units []*Unit, merged map[string]bool, asked []links.Asked) {
	keep := func(findings []Finding) (out []Finding) {
		for _, f := range findings {
			now := f.Stands(units, asked)
			if f.Blocking && now.Standing == standsDown {
				o.Down = append(o.Down, now)
			} else {
				out = append(out, now)
			}
		}
		return out
	}
	o.Stays, o.Asked = keep(o.Stays), keep(o.Asked)
	for _, a := range asked {
		// What was asked about something that is no unit now, such as one that was
		// deleted, is owed until it is settled: nothing else says that it is over.
		here, owes := 0, false
		for _, u := range units {
			if a.Of(u.ID, u.Unit) {
				here++
				owes = owes || !over(units, merged, u.Unit)
			}
		}
		if gone := here == 0 || here < len(a.Units); !owes && !gone {
			continue
		}
		if a.Waits() {
			o.Open = append(o.Open, a.Name)
		} else if a.Unfollowed() {
			o.Unfollowed = append(o.Unfollowed, a.Name)
		}
	}
}

// Patchable reports whether a run may patch a finding that is owed.
func (o Owed) Patchable() bool { return len(o.patchable()) > 0 }

func (o Owed) patchable() []Finding { return patchable(o.findings(), held(o.findings())) }

// Blocks reports whether a finding that is owed blocks.
func (o Owed) Blocks() bool {
	return slices.ContainsFunc(o.findings(), func(f Finding) bool { return f.Blocking })
}

func (o Owed) findings() []Finding { return slices.Concat(o.Stays, o.Asked) }

// waits are the names of all that waits in Forma, a list also when there is
// none.
func (o Owed) waits() []string { return append(append([]string{}, o.Open...), o.Unfollowed...) }

// besides are the names of names that no blocking finding is asked by: a verdict
// says each thing once.
func besides(names []string, findings []Finding) []string {
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return slices.ContainsFunc(findings, func(f Finding) bool { return f.Blocking && f.Asked == name })
	})
}

// Changes reports whether a run would say something else than the review prior
// of the same commits did, or has something to do about them: a patch is not
// followed up, a finding for the person was not asked, or something was decided
// since.
func (o Owed) Changes(prior Recorded) bool {
	return len(o.Patches) > 0 || len(o.Down) > 0 ||
		slices.ContainsFunc(o.findings(), func(f Finding) bool { return designed(f) && f.Standing == "" }) ||
		slices.ContainsFunc(prior.Waits, func(name string) bool { return !slices.Contains(o.Open, name) && !slices.Contains(o.Unfollowed, name) }) ||
		slices.ContainsFunc(prior.Open, func(name string) bool { return !slices.Contains(o.Open, name) })
}

// owedPatches are the units with a patch that some unit requiring them was not
// checked with. logs are the commits of each repository, newest first; merged
// are the units whose code is merged; has says whether a commit holds another,
// and landed whether it is merged.
func owedPatches(units []*Unit, logs map[string][]commit, did []Did, merged map[string]bool,
	has func(repository, of, in string) bool, landed func(repository, of string) bool) []OwedPatch {
	// A "no" is of the commit it was asked about, and of no other.
	no, yes := map[string]bool{}, map[string]bool{}
	for _, d := range did {
		if d.Commit != "" && d.Changed != nil {
			if *d.Changed {
				yes[d.Commit] = true
			} else {
				no[d.Commit] = true
			}
		}
	}
	var out []OwedPatch
	for _, u := range units {
		if !u.Built.Holds() {
			continue
		}
		var requiring []string
		for _, w := range units {
			if w.Built.Holds() && slices.Contains(w.Waits, u.Unit) {
				requiring = append(requiring, w.Unit)
			}
		}
		if len(requiring) == 0 {
			continue
		}
		// Its commits of this design, newest first: all but the oldest, which
		// built it, are patches, as is any that answers a finding.
		var own []commit
		for _, c := range logs[u.Repository] {
			if c.unit != u.ID {
				continue
			}
			if c.key != u.Key {
				break
			}
			own = append(own, c)
		}
		owed := OwedPatch{Unit: u.Unit}
		n := 0
		for i, c := range own {
			if i == len(own)-1 && len(c.findings) == 0 || no[c.hash] && !yes[c.hash] {
				continue
			}
			open := false
			for _, w := range requiring {
				if merged[w] && landed(u.Repository, c.hash) || slices.ContainsFunc(did, func(d Did) bool {
					return d.Unit == w && d.Checked() && has(u.Repository, c.hash, d.On[u.Repository])
				}) {
					continue
				}
				open = true
				if !slices.Contains(owed.Unchecked, w) {
					owed.Unchecked = append(owed.Unchecked, w)
				}
			}
			if !open {
				continue
			}
			if n++; n == 1 {
				owed.Commit, owed.Changed = c.hash, yes[c.hash]
			}
		}
		if n > 0 {
			// Of two patches it is not asked about each: they count as a change.
			owed.Changed = owed.Changed || n > 1
			out = append(out, owed)
		}
	}
	return out
}

// Owes is what the branches owe after the review prior, which is nil when none
// counts. spans are what is not merged, did what the recorded runs did, and
// asked what Forma holds of what was asked before.
func (a Answer) Owes(ctx context.Context, prior *Recorded, spans []Span, did []Did, asked []links.Asked) (Owed, error) {
	var owed Owed
	var failed error
	repositories := map[string]Repository{}
	tips, heads := map[string]string{}, map[string]string{}
	for _, r := range a.Repositories {
		if r.Path == "" || r.Problem != "" || r.Head == "" {
			continue
		}
		repositories[r.Name], tips[r.Name], heads[r.Name] = r, r.Base, r.Head
	}
	unmerged := map[string]bool{}
	for _, s := range spans {
		tips[s.Repository], heads[s.Repository], unmerged[s.Repository] = s.Tip, s.From, true
	}
	// Whether in holds of. A commit of a clone that is gone is in no history.
	has := func(repository, of, in string) bool {
		dir := repositories[repository].Path
		if dir == "" || !objectName.MatchString(of) || !objectName.MatchString(in) || !there(ctx, dir, of) || !there(ctx, dir, in) {
			return false
		}
		ok, err := contained(ctx, dir, of, in)
		if err != nil {
			failed = err
		}
		return ok
	}
	// Merged is what the history that was checked out before the branch holds.
	landed := func(repository, of string) bool { return has(repository, of, heads[repository]) }
	merged := map[string]bool{}
	logs := map[string][]commit{}
	for _, u := range a.Units {
		merged[u.Unit] = u.Built.Commit != "" && landed(u.Repository, u.Built.Commit)
		name := u.Repository
		if tip := tips[name]; u.Built.Holds() && logs[name] == nil && objectName.MatchString(tip) {
			log, err := commits(ctx, repositories[name].Path, "", tip)
			if err != nil {
				return owed, err
			}
			logs[name] = log
		}
	}
	if prior != nil {
		history := map[string]since{}
		for name := range repositories {
			then, tip := prior.Tips[name], tips[name]
			if then == "" {
				then = prior.Seen[name]
			}
			// Of a merged repository that the review did not see, nothing is known.
			if then == "" && !unmerged[name] {
				continue
			}
			var after since
			if then != tip {
				if !has(name, then, tip) {
					after.rewritten = true
				} else {
					var err error
					if after.commits, err = commits(ctx, repositories[name].Path, then, tip); err != nil {
						return owed, err
					}
				}
			}
			history[name] = after
		}
		owed.Stays, owed.Asked = owedFindings(identified(prior.Findings), prior.Keys, a.Units, merged, history, unmerged)
	}
	owed.decided(a.Units, merged, asked)
	owed.Patches = owedPatches(a.Units, logs, did, merged, has, landed)
	return owed, failed
}

// Of says whether tips are of the work on the branches of spans: one of them was
// never merged into what is checked out, or is gone, as after a rewrite.
func (a Answer) Of(ctx context.Context, tips map[string]string, spans []Span) (bool, error) {
	for _, s := range spans {
		tip := tips[s.Repository]
		i := slices.IndexFunc(a.Repositories, func(r Repository) bool { return r.Name == s.Repository })
		if tip == "" || i < 0 {
			continue
		}
		dir := a.Repositories[i].Path
		if !objectName.MatchString(tip) || !there(ctx, dir, tip) {
			return true, nil
		}
		if merged, err := contained(ctx, dir, tip, s.From); err != nil || !merged {
			return !merged, err
		}
	}
	return false, nil
}

// There reports whether a repository holds the commit that on names of it.
func (a Answer) There(ctx context.Context, repository string, on map[string]string) bool {
	i := slices.IndexFunc(a.Repositories, func(r Repository) bool { return r.Name == repository })
	return i >= 0 && objectName.MatchString(on[repository]) && there(ctx, a.Repositories[i].Path, on[repository])
}

// there reports whether a repository holds a commit.
func there(ctx context.Context, dir, hash string) bool {
	_, err := tool.GitRead(ctx, dir, nil, "--no-replace-objects", "cat-file", "-e", hash+"^{commit}")
	return err == nil
}

// commits are those of from..to, newest first, as their messages say them. With
// no from they are all of to's that name a unit.
func commits(ctx context.Context, dir, from, to string) ([]commit, error) {
	args := []string{"--no-replace-objects", "log", "-z", "--topo-order", "--format=%H%n%B"}
	if from != "" {
		args = append(args, from+".."+to)
	} else {
		args = append(args, "--grep=^"+unitTrailer, to)
	}
	log, err := tool.GitRead(ctx, dir, nil, args...)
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
