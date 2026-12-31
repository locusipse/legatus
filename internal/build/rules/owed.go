package rules

import (
	"slices"
	"strconv"
	"strings"

	"github.com/locusipse/legatus/internal/inquiry"
	"github.com/locusipse/legatus/internal/textual"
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

// Recorded is what is kept of a review whose branches are as it read them.
type Recorded struct {
	Graph    string            `json:"graph"`
	Tips     map[string]string `json:"tips"`
	Findings []Finding         `json:"findings"`
	// Whether an eval did not pass, or was not known to, on the final code.
	EvalsOpen bool `json:"evals_open"`
	// The key of each unit as it was read: a unit with another has changed.
	Keys map[string]string `json:"keys,omitempty"`
	// The commit each repository stood at, also one the review read nothing of,
	// as one that was merged: what comes after it is new to the review.
	Seen map[string]string `json:"seen,omitempty"`
	// The names of what waited in Forma.
	Waits []string `json:"waits,omitempty"`
	// Those of them that were not decided: the change of the others was not made.
	Open []string `json:"open,omitempty"`
	// How many blocking findings there were beside those kept here.
	Cut int `json:"cut,omitempty"`
}

// A Commit is one of a branch, as far as what is owed depends on it.
type Commit struct {
	Hash, Unit, Key string   // unit is its ID, "" for a commit a person made
	Findings        []string // the titles it answers, quoted
}

// Since is what a repository's branch got after the commit a review read.
type Since struct {
	Rewritten bool // that commit is not in the branch
	Commits   []Commit
}

// Identified gives each finding that has none an ID of its own.
func Identified(findings []Finding) []Finding {
	out, last := slices.Clone(findings), LastID(findings)
	for i := range out {
		if out[i].ID == "" {
			last++
			out[i].ID = "F" + strconv.Itoa(last)
		}
	}
	return out
}

func LastID(findings []Finding) int {
	last := 0
	for _, f := range findings {
		if n, err := strconv.Atoi(strings.TrimPrefix(f.ID, "F")); err == nil {
			last = max(last, n)
		}
	}
	return last
}

// Titled is how many of the findings a patch of a unit is told of have each
// title: a commit that answers a title answers them all only when it names it
// that often.
func Titled(findings []Finding) map[string]map[string]int {
	out, n := map[string]map[string]int{}, map[string]int{}
	for _, f := range findings {
		if !Fixable(f) || n[f.Units[0]] == MaxPatched {
			continue
		}
		unit := f.Units[0]
		if out[unit] == nil {
			out[unit] = map[string]int{}
		}
		out[unit][strconv.Quote(textual.Line(f.Title, MaxTitle))]++
		n[unit]++
	}
	return out
}

// OwedFindings sorts the findings of a review, whose units had the keys of then,
// by what has happened since. One that a patch answers, or that names only what
// is merged, is in neither list. A reviewer is asked of one only when it can
// look: a repository of its units is among the reviewed.
func OwedFindings(findings []Finding, then map[string]string, units []*Unit, merged map[string]bool,
	history map[string]Since, reviewed map[string]bool) (stays, asked []Finding) {
	now := map[string]*Unit{}
	for _, u := range units {
		now[u.Unit] = u
	}
	titles := Titled(findings)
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
			done = done && Over(units, merged, name)
		}
		if changed || done {
			continue
		}
		patched, person := false, false
		for repository, s := range history {
			if len(of) > 0 && !slices.Contains(of, repository) {
				continue
			}
			person = person || s.Rewritten || slices.ContainsFunc(s.Commits, func(c Commit) bool { return c.Unit == "" })
			if Fixable(f) && now[f.Units[0]] != nil && !s.Rewritten {
				title := strconv.Quote(textual.Line(f.Title, MaxTitle))
				patched = patched || slices.ContainsFunc(s.Commits, func(c Commit) bool {
					n := 0
					for _, t := range c.Findings {
						if t == title {
							n++
						}
					}
					return c.Unit == now[f.Units[0]].ID && n > 0 && n >= titles[f.Units[0]][title]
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

// Over reports whether a unit is merged with all that requires it.
func Over(units []*Unit, merged map[string]bool, name string) bool {
	return merged[name] && !slices.ContainsFunc(units, func(w *Unit) bool {
		return w.Built.Holds() && slices.Contains(w.Waits, name) && !merged[w.Unit]
	})
}

// Decided takes out the findings that a person turned down, says of the others
// how they stand in Forma, and names what else waits there.
func (o *Owed) Decided(units []*Unit, merged map[string]bool, asked []inquiry.Asked) {
	keep := func(findings []Finding) (out []Finding) {
		for _, f := range findings {
			now := f.Stands(units, asked)
			if f.Blocking && now.Standing == StandsDown {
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
				owes = owes || !Over(units, merged, u.Unit)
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
func (o Owed) Patchable() bool { return len(o.ToPatch()) > 0 }

func (o Owed) ToPatch() []Finding { return Patchable(o.All(), Held(o.All())) }

// Blocks reports whether a finding that is owed blocks.
func (o Owed) Blocks() bool {
	return slices.ContainsFunc(o.All(), func(f Finding) bool { return f.Blocking })
}

func (o Owed) All() []Finding { return slices.Concat(o.Stays, o.Asked) }

// Waits are the names of all that waits in Forma, a list also when there is
// none.
func (o Owed) Waits() []string { return append(append([]string{}, o.Open...), o.Unfollowed...) }

// Besides are the names of names that no blocking finding is asked by: a verdict
// says each thing once.
func Besides(names []string, findings []Finding) []string {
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
		slices.ContainsFunc(o.All(), func(f Finding) bool { return Designed(f) && f.Standing == "" }) ||
		slices.ContainsFunc(prior.Waits, func(name string) bool { return !slices.Contains(o.Open, name) && !slices.Contains(o.Unfollowed, name) }) ||
		slices.ContainsFunc(prior.Open, func(name string) bool { return !slices.Contains(o.Open, name) })
}

// OwedPatches are the units with a patch that some unit requiring them was not
// checked with. logs are the commits of each repository, newest first; merged
// are the units whose code is merged; has says whether a commit holds another,
// and landed whether it is merged.
func OwedPatches(units []*Unit, logs map[string][]Commit, did []Did, merged map[string]bool,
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
		var own []Commit
		for _, c := range logs[u.Repository] {
			if c.Unit != u.ID {
				continue
			}
			if c.Key != u.Key {
				break
			}
			own = append(own, c)
		}
		owed := OwedPatch{Unit: u.Unit}
		n := 0
		for i, c := range own {
			if i == len(own)-1 && len(c.Findings) == 0 || no[c.Hash] && !yes[c.Hash] {
				continue
			}
			open := false
			for _, w := range requiring {
				if merged[w] && landed(u.Repository, c.Hash) || slices.ContainsFunc(did, func(d Did) bool {
					return d.Unit == w && d.Checked() && has(u.Repository, c.Hash, d.On[u.Repository])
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
				owed.Commit, owed.Changed = c.Hash, yes[c.Hash]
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
