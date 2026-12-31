// Package rules is what a build decides from data alone: it is given what was
// read and answers, and reads no file, no repository and no design itself.
package rules

import (
	"fmt"
	"slices"
	"strings"
)

// The results of evals.
const (
	StatusPass = "pass"
	StatusFail = "fail"
	StatusSkip = "skip"
)

// How an eval is run, as `forma units` says.
const (
	ByCommand = "command" // the commands it names are run
	ByJudge   = "judge"   // another agent than the builder reads the code
	NotRun    = "skip"    // nothing can run it
)

// An Eval is one eval of a unit and how it is run.
type Eval struct {
	ID       string     `json:"id"`
	Node     string     `json:"node"`
	Kind     string     `json:"kind"`
	Text     string     `json:"text"`
	Given    []string   `json:"given,omitempty"`
	When     []string   `json:"when,omitempty"`
	Then     []string   `json:"then,omitempty"`
	Method   string     `json:"method"`
	Commands [][]string `json:"commands,omitempty"`
	Why      string     `json:"why,omitempty"` // of one that is not run
	// The other units a feature's accept line is about. It is run only when
	// they are built.
	Needs []string `json:"needs,omitempty"`
}

// A Result is one result of an eval, as `forma results` takes it.
type Result struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Measured string `json:"measured,omitempty"`
}

// A Unit is one unit of a design, as `forma units` gives it.
type Unit struct {
	Unit       string   `json:"unit"`
	ID         string   `json:"id"`
	Key        string   `json:"key"`        // changes when the unit must be built again
	Repository string   `json:"repository"` // "" when the design does not say
	Path       string   `json:"path"`
	Language   string   `json:"language"`
	Waits      []string `json:"waits"` // the units it requires: it is not built unless they are
	Evals      []Eval   `json:"evals"`
	// The units whose code its evals are about, beside its own.
	Covers []string `json:"covers"`
	// Accept lines of a feature it lands on that are another unit's. A build of
	// this unit runs one when all else the feature lands on is built already.
	Shared []Eval `json:"shared"`
	Spec   string `json:"spec"` // only for the unit that was asked for
	Built  Built  `json:"built"`
	// After are units it is built after and does not depend on.
	After []string `json:"-"`
}

// Built is what the commits in the history of one commit say of a unit.
type Built struct {
	State   string   `json:"state"` // built, changed, undone or never
	Commit  string   `json:"commit"`
	Amended bool     `json:"amended"` // the commit's tree is not the one the build committed
	Files   []string `json:"files"`   // every file a build of the unit added, changed or removed
	Read    []string `json:"read"`    // what the judge of the latest was given, by name
	Undone  []string `json:"undone"`  // files whose change is gone again
	Results []Result `json:"results"` // pass and skip
}

// The states of a unit that is built, or was.
const (
	StateBuilt   = "built"
	StateChanged = "changed"
	StateUndone  = "undone"
)

// Holds reports whether the unit is built as it is now, with its code still
// there.
func (b Built) Holds() bool { return b.State == StateBuilt }

// Within reports whether a file is at a placed path or under it. Letter case is
// not told apart, as some file systems do not.
func Within(file, path string) bool {
	return len(file) >= len(path) && strings.EqualFold(file[:len(path)], path) && (len(file) == len(path) || file[len(path)] == '/')
}

// Owns reports whether a file of u's repository is at or under the path of u,
// with no other unit placed closer above it. Units placed at the same path both
// own what is there. A unit placed at the repository's root owns nothing.
func Owns(all []*Unit, u *Unit, file string) bool {
	return u.Path != "" && Within(file, u.Path) && !slices.ContainsFunc(all, func(w *Unit) bool {
		return w.Repository == u.Repository && len(w.Path) > len(u.Path) && Within(file, w.Path)
	})
}

// Hidden reports of a file of u's repository whether it is the code of a unit
// that u requires or is judged with, and not u's own.
func Hidden(all []*Unit, u *Unit) func(file string) bool {
	return func(file string) bool {
		return !Owns(all, u, file) && slices.ContainsFunc(all, func(w *Unit) bool {
			return w.Repository == u.Repository && slices.Contains(u.Covers, w.Unit) && Owns(all, w, file)
		})
	}
}

// Order sets what each unit to build is built after: the last of those a
// feature lands on comes after the others, so that their code is there when
// its accept lines run. todo is in the order of the plan.
func Order(todo []*Unit) {
	at := map[string]int{}
	for i, u := range todo {
		at[u.Unit] = i + 1
	}
	for i, u := range todo {
		for _, e := range slices.Concat(u.Evals, u.Shared) {
			if slices.ContainsFunc(e.Needs, func(n string) bool { return at[n] > i+1 }) {
				continue // another of them is built later
			}
			for _, n := range e.Needs {
				if at[n] > 0 && !slices.Contains(u.After, n) {
					u.After = append(u.After, n)
				}
			}
		}
	}
}

// Waves orders the units to build: each is in the first wave after those of
// the units among them that it waits on or is built after.
func Waves(todo []*Unit) [][]*Unit {
	level := map[string]int{}
	in := map[string]bool{}
	for _, u := range todo {
		in[u.Unit] = true
	}
	out := [][]*Unit{}
	for left := todo; len(left) > 0; {
		var ready, rest []*Unit
		for _, u := range left {
			ok := true
			for _, w := range slices.Concat(u.Waits, u.After) {
				if _, done := level[w]; in[w] && !done {
					ok = false
				}
			}
			if ok {
				ready = append(ready, u)
			} else {
				rest = append(rest, u)
			}
		}
		if len(ready) == 0 { // After only points from a later name to an earlier one of a wave
			panic(fmt.Sprintf("build: no unit of %d is ready", len(left)))
		}
		for _, u := range ready {
			level[u.Unit] = len(out)
		}
		out = append(out, ready)
		left = rest
	}
	return out
}
