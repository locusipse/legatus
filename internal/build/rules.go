// Package build is what `lgs build` does without a model: the steps of its
// workflows. Forma says what the units of a design are and which of them are
// built; this package chooses their order, gives a builder and a judge their
// turns, runs the commands of the evals, commits each unit that passes to a
// branch of its own and gives Forma the results. A commit's trailers are the
// only record of what was built.
package build

import "github.com/locusipse/legatus/internal/build/rules"

// What is decided from data alone is package rules'; the names are kept here.
type (
	Eval   = rules.Eval
	Result = rules.Result
	Unit   = rules.Unit
	Built  = rules.Built
)

const (
	ByCommand = rules.ByCommand
	ByJudge   = rules.ByJudge
	NotRun    = rules.NotRun

	StatusPass = rules.StatusPass
	StatusFail = rules.StatusFail
	StatusSkip = rules.StatusSkip

	stateBuilt   = rules.StateBuilt
	stateChanged = rules.StateChanged
	stateUndone  = rules.StateUndone
)

var (
	Within = rules.Within
	Owns   = rules.Owns
	Hidden = rules.Hidden
	Order  = rules.Order
	Waves  = rules.Waves
)
